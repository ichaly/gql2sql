package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Only recognized formats can be stored or exported. Never derive an archive
// extension from the browser's file name or Content-Type.
var fileExtensions = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp",
	"text/plain": "txt", "text/csv": "csv", "application/json": "json", "application/pdf": "pdf", "application/zip": "zip",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   "docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         "xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",
	"audio/mpeg": "mp3", "audio/wav": "wav", "audio/ogg": "ogg", "video/mp4": "mp4", "video/webm": "webm",
}

func decodeImage(value any) (image.Image, string, int, error) {
	invalid := errors.New("invalid media")
	url, _ := value.(string)
	prefix, encoded, ok := strings.Cut(url, ",")
	if !ok || len(encoded) > base64.StdEncoding.EncodedLen(maxFile) {
		return nil, "", 0, invalid
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) > maxFile {
		return nil, "", 0, invalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || prefix != "data:image/"+format+";base64" || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 12_000_000 {
		return nil, "", 0, invalid
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", 0, invalid
	}
	return src, format, len(data), nil
}

type variant struct {
	width, height, quality int
	fit, format            string
}

func (my variant) render(src image.Image, x, y int) (string, error) {
	w, h := my.width, my.height
	if w < 1 || w > 1024 || h < 1 || h > 1024 {
		return "", unavailable
	}
	rect := src.Bounds()
	target := image.Rect(0, 0, w, h)
	switch my.fit {
	case "cover":
		rect = focusCrop(rect, w, h, x, y)
	case "contain", "inside":
		sw, sh := rect.Dx(), rect.Dy()
		tw, th := min(w, max(1, sw*h/sh)), min(h, max(1, sh*w/sw))
		if my.fit == "inside" {
			w, h = min(sw, tw), min(sh, th)
			tw, th = w, h
		}
		target = image.Rect(0, 0, tw, th).Add(image.Pt((w-tw)/2, (h-th)/2))
	case "fill":
	default:
		return "", unavailable
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	op := draw.Src
	if my.format == "jpeg" {
		draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
		op = draw.Over
	}
	draw.ApproxBiLinear.Scale(dst, target, src, rect, op, nil)
	var buf bytes.Buffer
	var err error
	switch my.format {
	case "jpeg":
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: my.quality})
	case "png":
		err = png.Encode(&buf, dst)
	default:
		return "", unavailable
	}
	if err != nil {
		return "", err
	}
	return "data:image/" + my.format + ";base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func fileMetadata(value any) (map[string]any, error) {
	url, _ := value.(string)
	prefix, encoded, ok := strings.Cut(url, ";base64,")
	kind, _ := strings.CutPrefix(prefix, "data:")
	if !ok || fileExtensions[kind] == "" {
		return nil, invalidUpload
	}
	if !strings.HasPrefix(kind, "image/") {
		// The upload resolver already verified the decoded size and SHA-256.
		return map[string]any{"file_version": digest(url), "image_flag": 0, "preview": nil, "mime_type": kind, "file_size": base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(encoded, "="))), "width": nil, "height": nil}, nil
	}

	src, format, size, err := decodeImage(value)
	if err != nil {
		return nil, err
	}
	const edge = 256
	rect := src.Bounds()
	w, h := rect.Dx(), rect.Dy()
	preview, err := (variant{width: edge, height: edge, fit: "inside", format: "png"}).render(src, 0, 0)
	if err != nil {
		return nil, err
	}
	return map[string]any{"file_version": digest(url), "image_flag": 1, "preview": preview, "mime_type": "image/" + format, "file_size": size, "width": w, "height": h}, nil
}

// The focal point uses hundredths of a percent, so replacing an image keeps
// the same relative position. Clamp the crop before scaling to avoid padding.
func focusCrop(rect image.Rectangle, w, h, x, y int) image.Rectangle {
	sw, sh := rect.Dx(), rect.Dy()
	cw, ch := min(sw, max(1, sh*w/h)), min(sh, max(1, sw*h/w))
	left := rect.Min.X + max(0, min(sw-cw, sw*x/10000-cw/2))
	top := rect.Min.Y + max(0, min(sh-ch, sh*y/10000-ch/2))
	return image.Rect(left, top, left+cw, top+ch)
}

func (my *objects) assetVariant(d catalog.Dialect) engine.Action {
	const fields = "SELECT a.file_data,a.focal_x,a.focal_y"
	where := " WHERE a.image_flag=1 AND a.tenant_id=" + d.Bind(1) + " AND a.id=" + d.Bind(2)
	direct := fields + " FROM app_assets a" + where
	preset := fields + ",p.width,p.height,p.fit,p.format,p.quality FROM app_assets a JOIN app_asset_presets p ON p.tenant_id=a.tenant_id" + where + " AND p.id=" + d.Bind(3)
	return engine.Action{Resource: "AppAsset", Type: gql.String, Description: "按预设或指定宽高生成变体，返回 data URL。预设与宽高互斥。", Args: gql.FieldConfigArgument{
		"id": {Type: gql.NewNonNull(gql.ID)}, "preset": {Type: gql.ID, Description: "当前租户的变体预设 ID。"}, "width": {Type: gql.Int, Description: "焦点裁剪 PNG 宽度，1 至 1024。"}, "height": {Type: gql.Int, Description: "焦点裁剪 PNG 高度，1 至 1024。"},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		var url string
		var x, y int
		v := variant{fit: "cover", format: "png"}
		query := direct
		args := []any{g.Tenant, a["id"]}
		dest := []any{&url, &x, &y}
		if id := a["preset"]; id != nil {
			if a["width"] != nil || a["height"] != nil {
				return nil, unavailable
			}
			query = preset
			args = append(args, id)
			dest = append(dest, &v.width, &v.height, &v.fit, &v.format, &v.quality)
		} else {
			v.width, _ = a["width"].(int)
			v.height, _ = a["height"].(int)
			if v.width < 1 || v.width > 1024 || v.height < 1 || v.height > 1024 {
				return nil, unavailable
			}
		}
		rows, err := r.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		if !rows.Next() {
			rows.Close()
			return nil, rows.Err()
		}
		err = rows.Scan(dest...)
		rows.Close()
		if err != nil {
			return nil, err
		}
		url, err = my.read(ctx, url)
		if err != nil {
			return nil, err
		}
		src, _, _, err := decodeImage(url)
		if err != nil {
			return nil, err
		}
		return v.render(src, x, y)
	}}
}

// Both readers consume original bytes. Share their memory budget and refuse
// additional row predicates until the corresponding SQL can enforce them.
func (my *objects) registerMedia(cfg *engine.Config, d catalog.Dialect) {
	policy := cfg.Policy
	slots := make(chan struct{}, 2)
	for name, action := range map[string]engine.Action{"assetVariant": my.assetVariant(d), "assetArchive": my.assetArchive(d)} {
		run := action.Run
		action.Run = func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
			if len(g.Match) != 1 || g.Match["tenant_id"] != g.Tenant {
				return nil, unavailable
			}
			check := func(resource string, fields ...string) bool {
				scope, err := policy(ctx, engine.Access{Resource: resource, Action: "list", Fields: fields, Reads: fields})
				return err == nil && scope.Tenant == g.Tenant && len(scope.Match) == 0
			}
			if name == "assetVariant" {
				if !check("AppAsset", "id", "file_data", "image_flag", "focal_x", "focal_y") || a["preset"] != nil && !check("AppAssetPreset", "id", "width", "height", "fit", "format", "quality") {
					return nil, unavailable
				}
			} else if !check("AppAsset", "id", "name", "filename_download", "folder_id", "file_data", "mime_type", "file_size") || a["folder"] != nil && !check("AppFolder", "id", "name", "parent_id") {
				return nil, unavailable
			}
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return run(ctx, r, g, a)
		}
		cfg.Queries[name] = action
	}
}
