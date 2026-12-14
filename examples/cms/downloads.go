package main

import (
	"context"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/files"
)

func (my *objects) chunks() engine.Extension {
	c := files.Chunks{Table: "app_assets", Name: "assetChunk", Data: "file_data", Version: "file_version", MIME: "mime_type", Size: "file_size"}
	if my != nil {
		c.Read = func(ctx context.Context, key, version string, offset, count int) (string, error) {
			if key != version || offset+count > maxFile {
				return "", unavailable
			}
			return my.encoded(ctx, key, offset, count)
		}
	}
	return c.Register
}

func validKey(key string) bool { return len(key) == 64 && strings.Trim(key, "0123456789abcdef") == "" }
