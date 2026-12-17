package main

import (
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"
)

func TestNoticeMessage(t *testing.T) {
	const url = "https://cms.example.invalid/app/#/notifications"
	body := "**消息** ![photo](https://images.invalid/photo) <b>text</b> " + strings.Repeat("长", 120)
	for _, tc := range []struct{ lang, label, link string }{
		{"zh-CN", "管理邮件通知", url}, {"en-US", "Manage email notifications", url}, {"en-US", "", ""},
	} {
		typ, raw, err := noticeMessage("<Title>", body, tc.lang, tc.link)
		if err != nil {
			t.Fatal(err)
		}
		kind, params, err := mime.ParseMediaType(typ)
		if err != nil || kind != "multipart/alternative" {
			t.Fatal(typ, err)
		}
		r := multipart.NewReader(strings.NewReader(raw), params["boundary"])
		for _, part := range []string{"plain", "html"} {
			p, err := r.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Header.Get("Content-Type"); got != "text/"+part+"; charset=UTF-8" {
				t.Fatal(got)
			}
			b, err := io.ReadAll(p)
			if err != nil {
				t.Fatal(err)
			}
			s := string(b)
			if part == "plain" {
				want := body
				if tc.link != "" {
					want += "\r\n\r\n" + tc.label + "\r\n" + url
				}
				if s != want {
					t.Fatalf("plain %q", s)
				}
			} else {
				if !strings.Contains(s, `lang="`+tc.lang+`"`) || !strings.Contains(s, "<h1>&lt;Title&gt;</h1>") || !strings.Contains(s, "<strong>消息</strong>") || strings.Contains(s, "images.invalid") || strings.Contains(s, "<b>") {
					t.Fatal(s)
				}
				if tc.link == "" && strings.Contains(s, "<footer>") || tc.link != "" && !strings.Contains(s, `<a href="`+url+`">`+tc.label+"</a>") {
					t.Fatal(s)
				}
			}
		}
		if _, err := r.NextPart(); err != io.EOF {
			t.Fatal(err)
		}
	}
}

func TestNoticePublicURL(t *testing.T) {
	t.Setenv("CMS_SMTP_PORT", "2525")
	for _, link := range []string{"http://example.invalid", "https://cms.example.invalid/?a=b", "https://cms.example.invalid/#app"} {
		t.Setenv("CMS_PUBLIC_URL", link)
		if _, err := newSecurity(":memory:"); err == nil {
			t.Fatal(link)
		}
	}
}
