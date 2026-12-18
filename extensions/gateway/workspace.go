package gateway

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
)

// ServiceNames lists the only backends that a published configuration can select.
func (my Config) ServiceNames() ([]string, error) {
	names := make([]string, len(my.Services))
	for i, s := range my.Services {
		names[i] = s.Name
	}
	slices.Sort(names)
	if len(names) > 0 && (names[0] == "" || len(slices.Compact(names)) != len(names)) {
		return nil, fmt.Errorf("duplicate or empty service name")
	}
	return names, nil
}

// Compose keeps addresses and credentials in the host's trusted service list.
func (my Config) Compose(ctx context.Context, module string, local *engine.Engine, names []string, links map[string]string) (http.Handler, error) {
	available := make(map[string]Service, len(my.Services))
	for _, s := range my.Services {
		available[s.Name] = s
	}
	my.management = module
	my.Services = []Service{{Name: module, Local: local}}
	for _, name := range names {
		s, ok := available[name]
		if !ok {
			return nil, fmt.Errorf("unknown service %s", name)
		}
		my.Services = append(my.Services, s)
	}
	merged := make(map[string]string, len(links)+len(my.Relations))
	maps.Copy(merged, links)
	for key, to := range my.Relations {
		if _, ok := links[key]; ok {
			return nil, fmt.Errorf("duplicate relation %s", key)
		}
		merged[key] = to
	}
	my.Relations = merged
	return Compose(ctx, my)
}
