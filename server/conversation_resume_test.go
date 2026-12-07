package server

import "testing"

func TestChatUserTextFromDetail(t *testing.T) {
	cases := []struct {
		name   string
		detail string
		want   string
	}{
		{"plain text", "hello world", "hello world"},
		{"attachment blob", `{"text":"看这个文件","attachments":[{"path":"a.txt"}]}`, "看这个文件"},
		{"attachment blob empty text", `{"text":"","attachments":[{"path":"a.txt"}]}`, ""},
		{"empty", "", ""},
		{"whitespace", "  \n ", ""},
		{"malformed json object", `{not json`, ""},
		{"json array is not blob", `["x"]`, `["x"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatUserTextFromDetail(tc.detail); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
