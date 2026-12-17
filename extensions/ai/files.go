package ai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxFileBytes limits the raw upload before multipart framing.
const MaxFileBytes = 50 << 20

// Files uploads an already authorized file. Only the host supplies the key
// and transport. It must verify the content type against the actual data.
type Files struct {
	Provider  string
	Key       string            `json:"-"`
	Transport http.RoundTripper `json:"-"`
}

// FileRef belongs to the account and provider that uploaded it.
type FileRef struct {
	Provider, ID, Name, MediaType string
	Size                          int64
	ExpiresAt                     time.Time
}

func validFile(name, media string) bool {
	if !utf8.ValidString(name) || strings.TrimSpace(name) == "" || len(name) > 255 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	switch media {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "application/pdf", "text/plain", "audio/mpeg", "audio/wav", "video/mp4":
		return true
	}
	return false
}

const googleFiles = "https://generativelanguage.googleapis.com"

// Upload sends the file without building a second copy of its contents.
func (my Files) Upload(ctx context.Context, name, media string, data []byte) (FileRef, error) {
	if len(data) == 0 || len(data) > MaxFileBytes || !validFile(name, media) || strings.TrimSpace(my.Key) == "" {
		return FileRef{}, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	file := FileRef{Provider: my.Provider, Name: name, MediaType: media, Size: int64(len(data))}
	var body io.Reader = bytes.NewReader(data)
	size := file.Size
	h := http.Header{}
	var endpoint string
	switch my.Provider {
	case "openai", "anthropic":
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		if my.Provider == "openai" {
			endpoint = "https://api.openai.com/v1/files"
			h.Set("Authorization", "Bearer "+my.Key)
			if err := w.WriteField("purpose", "user_data"); err != nil {
				return FileRef{}, err
			}
		} else {
			endpoint = "https://api.anthropic.com/v1/files"
			h.Set("x-api-key", my.Key)
			h.Set("anthropic-version", "2023-06-01")
			h.Set("anthropic-beta", "files-api-2025-04-14")
		}
		h.Set("Content-Type", w.FormDataContentType())
		disposition := mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": name})
		if _, err := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {disposition}, "Content-Type": {media}}); err != nil {
			return FileRef{}, err
		}
		split := buf.Len()
		if err := w.Close(); err != nil {
			return FileRef{}, err
		}
		body = io.MultiReader(bytes.NewReader(buf.Bytes()[:split]), body, bytes.NewReader(buf.Bytes()[split:]))
		size += int64(buf.Len())
	case "google":
		metadata, err := json.Marshal(map[string]any{"file": map[string]string{"display_name": name}})
		if err != nil {
			return FileRef{}, invalid
		}
		h.Set("Content-Type", "application/json")
		h.Set("X-Goog-Api-Key", my.Key)
		h.Set("X-Goog-Upload-Protocol", "resumable")
		h.Set("X-Goog-Upload-Command", "start")
		h.Set("X-Goog-Upload-Header-Content-Length", strconv.Itoa(len(data)))
		h.Set("X-Goog-Upload-Header-Content-Type", media)
		res, err := my.post(ctx, googleFiles+"/upload/v1beta/files", h, bytes.NewReader(metadata), int64(len(metadata)))
		if err != nil {
			return FileRef{}, err
		}
		res.Body.Close()
		endpoint = res.Header.Get("X-Goog-Upload-URL")
		u, err := url.Parse(endpoint)
		if err != nil || u.User != nil || u.Scheme+"://"+u.Host != googleFiles || !strings.HasPrefix(u.Path, "/upload/") || u.Fragment != "" {
			return FileRef{}, invalid
		}
		h = http.Header{}
		h.Set("Content-Type", media)
		h.Set("X-Goog-Upload-Command", "upload, finalize")
		h.Set("X-Goog-Upload-Offset", "0")
	default:
		return FileRef{}, invalid
	}
	res, err := my.post(ctx, endpoint, h, body, size)
	if err != nil {
		return FileRef{}, err
	}
	defer res.Body.Close()
	return file.receipt(res.Body)
}

func (my Files) post(ctx context.Context, endpoint string, headers http.Header, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, invalid
	}
	req.Header, req.ContentLength = headers, size
	client := modelClient(my.Transport)
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, invalid
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, invalid
	}
	return res, nil
}

func (my FileRef) receipt(body io.Reader) (FileRef, error) {
	name, media := my.Name, my.MediaType
	raw, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return FileRef{}, invalid
	}
	var out struct {
		ID    string `json:"id"`
		Bytes *int64 `json:"bytes"`
		Size  *int64 `json:"size_bytes"`
		Name  string `json:"filename"`
		Media string `json:"mime_type"`
		File  struct {
			URI    string    `json:"uri"`
			Name   string    `json:"displayName"`
			Media  string    `json:"mimeType"`
			Size   *int64    `json:"sizeBytes,string"`
			Expiry time.Time `json:"expirationTime"`
		} `json:"file"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return FileRef{}, invalid
	}
	my.ID = out.ID
	var reported *int64
	switch my.Provider {
	case "openai":
		reported = out.Bytes
	case "anthropic":
		my.Name, my.MediaType, reported = cmp.Or(out.Name, name), cmp.Or(out.Media, media), out.Size
	case "google":
		f := out.File
		my.ID, my.ExpiresAt = f.URI, f.Expiry
		my.Name, my.MediaType, reported = cmp.Or(f.Name, name), cmp.Or(f.Media, media), f.Size
		if !strings.HasPrefix(my.ID, googleFiles+"/v1beta/files/") || !validRef(strings.TrimPrefix(my.ID, googleFiles+"/v1beta/files/")) || !my.ExpiresAt.IsZero() && !my.ExpiresAt.After(time.Now()) {
			return FileRef{}, invalid
		}
	}
	if (my.Provider != "google" && !validRef(my.ID)) || (reported != nil && *reported != my.Size) ||
		my.MediaType != media || !validFile(my.Name, my.MediaType) {
		return FileRef{}, invalid
	}
	return my, nil
}

var validRef = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,512}$`).MatchString
