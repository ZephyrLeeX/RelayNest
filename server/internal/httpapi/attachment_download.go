package httpapi

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"relaynest/server/internal/attachments"
	"relaynest/server/internal/bots"
)

func (h *AttachmentHandler) DownloadAttachment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := attachmentBearer(w, r)
	if !ok {
		return
	}
	unavailable := func() { probeHeaders(w); probeError(w, 503, "INSTANCE_UNAVAILABLE", "实例暂不可用", true) }
	if h == nil || h.store == nil {
		unavailable()
		return
	}
	d, err := attachments.NewDownloader(h.repo, h.files, func() { slog.Error("附件健康异常", "code", "ATTACHMENT_MISSING") })
	if err != nil {
		unavailable()
		return
	}
	// 仅授权事务成功提交且文件已通过校验后进入回调。写失败时直接终止，禁止拼接 JSON。
	started := false
	stream := func(a attachments.Attachment, src io.ReadSeeker) error {
		started = true
		return serveAttachment(w, r, a, src)
	}
	ctx := r.Context()
	id := r.PathValue("id")
	var access BotAccess
	identity, match, err := h.bots.DiscoverAPIIdentity(ctx, token)
	switch match {
	case bots.APIMatched:
		if err == nil {
			err = d.Bot(ctx, h.store.Write, identity, id, stream)
		}
	case bots.APINoMatch:
		if err != nil || h.authorize == nil {
			unavailable()
			return
		}
		access, ok = h.authorize(w, r, true)
		if !ok {
			return
		}
		if access.AndroidSessionID == "" || access.Write == nil || access.SessionError == nil {
			unavailable()
			return
		}
		err = d.Administrator(ctx, attachments.AuthorizedWrite(access.Write), access.AndroidSessionID, id, stream)
	default:
		unavailable()
		return
	}
	if err == nil {
		return
	}
	if started {
		panic(http.ErrAbortHandler)
	}
	switch {
	case errors.Is(err, attachments.ErrAttachmentMissing):
		botError(w, 404, "ATTACHMENT_MISSING")
	case errors.Is(err, bots.ErrNotFound), errors.Is(err, bots.ErrUnauthorized), errors.Is(err, bots.ErrForbidden):
		messageError(w, err)
	case access.SessionError != nil:
		access.SessionError(w, err)
	default:
		unavailable()
	}
}

func attachmentDisposition(name string) string {
	// 上传文件名仅供显示。剥离目录、控制符和方向控制符，避免接收端二次解码路径。
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) || strings.ContainsRune(`%<>:"|?*`, c) {
			return '_'
		}
		return c
	}, name)
	name = strings.Trim(name, " .")
	if name == "" || name == "/" {
		name = "download"
	}
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

func attachmentNotModified(headers []string, tag string) bool {
	for _, line := range headers {
		for line != "" {
			line = strings.TrimSpace(line)
			if line == "*" {
				return true
			}
			line = strings.TrimPrefix(line, "W/")
			if !strings.HasPrefix(line, "\"") {
				break
			}
			// 引号内允许逗号，不能直接按逗号拆分。
			value, rest, ok := strings.Cut(line[1:], "\"")
			if !ok {
				break
			}
			rest = strings.TrimSpace(rest)
			if rest != "" && rest[0] != ',' {
				break
			}
			if value == tag[1:len(tag)-1] {
				return true
			}
			line = strings.TrimPrefix(rest, ",")
		}
	}
	return false
}

func attachmentIfRange(values []string, tag string, modified time.Time) bool {
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 {
		return false
	}
	if values[0] == tag {
		return true
	}
	date, err := http.ParseTime(values[0])
	return err == nil && !modified.IsZero() && date.Equal(modified.Truncate(time.Second))
}

const downloadType = "application/octet-stream"

func serveAttachment(w http.ResponseWriter, r *http.Request, a attachments.Attachment, src io.ReadSeeker) error {
	tag := fmt.Sprintf(`"%x"`, a.SHA256)
	// ready 内容不可变，创建时间作为 HTTP 日期校验值。
	modified, _ := time.Parse(time.RFC3339Nano, a.CreatedAt)
	headers := w.Header()
	validators := func() {
		headers.Set("ETag", tag)
		headers.Set("Accept-Ranges", "bytes")
		headers.Set("X-Content-Type-Options", "nosniff")
		if !modified.IsZero() {
			headers.Set("Last-Modified", modified.UTC().Format(http.TimeFormat))
		}
	}
	if attachmentNotModified(r.Header.Values("If-None-Match"), tag) {
		validators()
		w.WriteHeader(304)
		return nil
	}
	status := 200
	parts := []byteInterval{{0, a.Size}}
	if values := r.Header.Values("Range"); len(values) > 0 && attachmentIfRange(r.Header.Values("If-Range"), tag, modified) {
		var ok bool
		parts, ok = attachmentRanges(values[0], a.Size)
		if !ok || len(values) != 1 {
			botError(w, 400, "INVALID_REQUEST")
			return nil
		}
		if len(parts) == 0 {
			headers.Set("Content-Range", fmt.Sprintf("bytes */%d", a.Size))
			botError(w, 416, "RANGE_NOT_SATISFIABLE")
			return nil
		}
		status = 206
	}
	validators()
	headers.Set("Content-Disposition", attachmentDisposition(a.Filename))
	headers.Set("Content-Type", downloadType)
	length := parts[0].length
	boundary := ""
	if len(parts) > 1 {
		boundary = rand.Text()
		headers.Set("Content-Type", "multipart/byteranges; boundary="+boundary)
		// 所有可变字段仅由服务端生成；计长与输出使用完全相同的 ASCII 头，不缓冲文件。
		length = int64(len(boundary) + 6)
		for _, p := range parts {
			length += int64(len(p.prefix(boundary, a.Size))+2) + p.length
		}
	} else if status == 206 {
		headers.Set("Content-Range", parts[0].contentRange(a.Size))
	}
	headers.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return nil
	}
	for _, p := range parts {
		if boundary != "" {
			if _, err := io.WriteString(w, p.prefix(boundary, a.Size)); err != nil {
				return err
			}
		}
		if _, err := src.Seek(p.start, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(w, src, p.length); err != nil {
			return err
		}
		if boundary != "" {
			if _, err := io.WriteString(w, "\r\n"); err != nil {
				return err
			}
		}
	}
	if boundary != "" {
		_, err := io.WriteString(w, "--"+boundary+"--\r\n")
		return err
	}
	return nil
}

type byteInterval struct{ start, length int64 }

func (p byteInterval) contentRange(size int64) string {
	return fmt.Sprintf("bytes %d-%d/%d", p.start, p.start+p.length-1, size)
}
func (p byteInterval) prefix(boundary string, size int64) string {
	return "--" + boundary + "\r\nContent-Type: " + downloadType + "\r\nContent-Range: " + p.contentRange(size) + "\r\n\r\n"
}

// 契约未限制十进制数字长度。先比较规范化文本判定逆序，再按 int64 饱和值裁剪。
func rangeNumber(s string) (string, int64, bool) {
	if s == "" {
		return "", 0, true
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return "", 0, false
		}
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		s = "0"
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return s, n, true
}

func attachmentRanges(raw string, size int64) ([]byteInterval, bool) {
	rest, ok := strings.CutPrefix(raw, "bytes=")
	if !ok {
		return nil, false
	}
	var parts []byteInterval
	for {
		spec, next, more := strings.Cut(rest, ",")
		lo, hi, dash := strings.Cut(spec, "-")
		a, start, validA := rangeNumber(lo)
		b, end, validB := rangeNumber(hi)
		if !dash || !validA || !validB || a == "" && b == "" {
			return nil, false
		}
		if a != "" && b != "" && (len(a) > len(b) || len(a) == len(b) && a > b) {
			return nil, false
		}
		if a == "" {
			start = max(0, size-end)
		}
		if a == "" || b == "" || end >= size {
			end = size - 1
		}
		if start <= end {
			parts = append(parts, byteInterval{start, end - start + 1})
		}
		if !more {
			break
		}
		rest = strings.TrimLeft(next, " ")
	}
	// 合并重叠范围，避免一个请求重复传输大量相同字节。互不重叠时保留请求顺序。
	if len(parts) < 2 {
		return parts, true
	}
	sorted := slices.Clone(parts)
	slices.SortFunc(sorted, func(a, b byteInterval) int { return cmp.Compare(a.start, b.start) })
	merged := sorted[:0]
	for _, p := range sorted {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if p.start < last.start+last.length {
				last.length = max(last.length, p.start+p.length-last.start)
				continue
			}
		}
		merged = append(merged, p)
	}
	if len(merged) < len(parts) {
		return merged, true
	}
	return parts, true
}
