package httpapi

import (
	"mime"
	"slices"
	"strings"
	"testing"
)

func TestAttachmentDownloadRanges(t *testing.T) {
	huge := strings.Repeat("9", 100)
	for _, s := range []string{"", "bytes=", "bytes=-", "bytes=9-2", "bytes=0-3,4-1", "bytes=1-2,", "bytes= 0-", "bytes=0- ,1-", "bytes=0-,\t1-", "bytes=０-", "bytes=1-\n", "bytes=+2-", "Bytes=1-", "bytes=" + huge + "-" + huge[1:]} {
		if _, ok := attachmentRanges(s, 8); ok {
			t.Errorf("应拒绝 %q", s)
		}
	}
	for _, tc := range []struct {
		raw  string
		size int64
		want []byteInterval
	}{
		{"0-1,-1,2-", 0, nil},
		{"0002-0003,   80-,-0,6-", 8, []byteInterval{{2, 2}, {6, 2}}},
		{"-" + huge, 8, []byteInterval{{0, 8}}},
		{huge + "-,1-" + huge, 8, []byteInterval{{1, 7}}},
		{"-2,1-2", 8, []byteInterval{{6, 2}, {1, 2}}},
		{"0-,0-,2-4", 8, []byteInterval{{0, 8}}},
	} {
		got, ok := attachmentRanges("bytes="+tc.raw, tc.size)
		if !ok || !slices.Equal(got, tc.want) {
			t.Errorf("%s 得到 %v", tc.raw, got)
		}
	}
}

func TestAttachmentDownloadDisposition(t *testing.T) {
	for _, name := range []string{"../../路径/文件.txt", "..\\私有\\evil\r\nX-Injected: yes", "/", "..", "%2f%5c", "x\u202e.exe"} {
		value := attachmentDisposition(name)
		media, params, err := mime.ParseMediaType(value)
		got := params["filename"]
		if err != nil || media != "attachment" || got == "" || strings.ContainsAny(got, "/\\\r\n%\u202e") || strings.Contains(value, "路径") || strings.Contains(value, "..") {
			t.Fatal(value, err)
		}
	}
}
