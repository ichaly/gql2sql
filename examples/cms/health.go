package main

import (
	"context"
	"errors"
	"runtime/debug"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/health"
)

func serviceHealth(store *objects, url string) engine.Extension {
	source := health.Source{
		ServiceID: url, Timeout: 3 * time.Second,
		Info: func(ctx context.Context) bool {
			who, _ := ctx.Value(identity{}).(session)
			return who.id != "" && who.share == ""
		},
		Details: func(ctx context.Context) bool { who, _ := ctx.Value(identity{}).(session); return who.role == "admin" },
		Checks:  []health.Check{{Name: "database", Component: "datastore", WarnAfter: time.Second, Run: health.Database}},
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		source.ReleaseID = info.Main.Version
	}
	if store != nil {
		source.Checks = append(source.Checks, health.Check{Name: "assets", Component: "objectstore", WarnAfter: time.Second, Run: func(ctx context.Context, _ engine.Runner) error {
			exists, err := store.client.BucketExists(ctx, store.bucket)
			if err != nil || !exists {
				return errors.New("object store unavailable")
			}
			return nil
		}})
	}
	return source.Register
}
