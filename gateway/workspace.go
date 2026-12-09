package gateway

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
)

// Register offers only host-approved services and their credential transport to the console.
func Register(reg *admin.Registry, c Config) error {
	services := map[string]Service{}
	for _, s := range c.Services {
		if _, ok := services[s.Name]; ok || s.Name == "" {
			return fmt.Errorf("duplicate or empty service name")
		}
		services[s.Name] = s
	}
	reg.Services = slices.Sorted(maps.Keys(services))
	reg.Compose = func(ctx context.Context, module string, local *engine.Engine, spec admin.Gateway) (http.Handler, error) {
		cfg := c
		cfg.management = module
		cfg.Services = []Service{{Name: module, Local: local}}
		for _, n := range spec.Services {
			s, ok := services[n]
			if !ok {
				return nil, fmt.Errorf("unknown service %s", n)
			}
			cfg.Services = append(cfg.Services, s)
		}
		cfg.Relations = maps.Clone(c.Relations)
		if cfg.Relations == nil {
			cfg.Relations = map[string]string{}
		}
		for _, l := range spec.Relations {
			if _, ok := cfg.Relations[l.From]; ok {
				return nil, fmt.Errorf("duplicate relation %s", l.From)
			}
			cfg.Relations[l.From] = l.To
		}
		return Compose(ctx, cfg)
	}
	return nil
}
