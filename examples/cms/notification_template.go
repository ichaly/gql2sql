package main

import (
	"bytes"
	"html/template"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

var noticeTemplate = template.Must(template.New("notice").Parse(`<!doctype html><html lang="{{.Language}}"><body>
<h1>{{.Subject}}</h1>
{{.Content}}
{{if .Link}}<footer><a href="{{.Link}}">{{.Label}}</a></footer>{{end}}
</body></html>`))

func noticeMessage(subject, body, language, link string) (string, string, error) {
	label := "管理邮件通知"
	if language == "en-US" {
		label = "Manage email notifications"
	} else {
		language = "zh-CN"
	}
	source := []byte(body)
	doc := noticeMarkdown.Parser().Parse(text.NewReader(source))
	// Keep remote images out of email, including those nested in links.
	var images []ast.Node
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && n.Kind() == ast.KindImage {
			images = append(images, n)
		}
		return ast.WalkContinue, nil
	})
	for _, image := range images {
		image.Parent().RemoveChild(image.Parent(), image)
	}
	var content, html, mail bytes.Buffer
	if err := noticeMarkdown.Renderer().Render(&content, source, doc); err != nil {
		return "", "", err
	}
	data := struct {
		Subject, Language, Link, Label string
		Content                        template.HTML
	}{subject, language, link, label, template.HTML(content.String())}
	if err := noticeTemplate.Execute(&html, data); err != nil {
		return "", "", err
	}
	if link != "" {
		body += "\n\n" + label + "\n" + link
	}
	writer := multipart.NewWriter(&mail)
	for _, part := range []struct{ kind, body string }{{"plain", body}, {"html", html.String()}} {
		w, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/" + part.kind + "; charset=UTF-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return "", "", err
		}
		q := quotedprintable.NewWriter(w)
		if _, err = q.Write([]byte(part.body)); err != nil {
			return "", "", err
		}
		if err = q.Close(); err != nil {
			return "", "", err
		}
	}
	err := writer.Close()
	return mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": writer.Boundary()}), mail.String(), err
}

// Only the default renderer's output is trusted. Never enable raw HTML.
var noticeMarkdown = goldmark.New()
