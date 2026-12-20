package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	js "github.com/go-quickjs/go-quickjs"
	lru "github.com/hashicorp/golang-lru/v2"
)

// Cache validated source only. Each invocation owns its module state.
type operationModule struct {
	id, source string
}

var operationID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
var operationModules, _ = lru.New[string, *operationModule](16)
var operationRef = regexp.MustCompile(`\{\{\s*(\$last|\$trigger|\$accountability|[A-Za-z0-9_]+)[.}\s\[]`)
var rejectedOperation = errors.New("operation rejected")

func (my *operationModule) invoke(ctx context.Context, src, options string, data map[string]string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	run, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	vm := js.New(js.WithMemoryLimit(32<<20), js.WithStackSize(32<<10))
	defer vm.Close()
	vm.SetCanBlock(false)
	module, err := vm.EvalModuleContext(run, "operation", cmp.Or(src, my.source))
	if err != nil {
		return "", cmp.Or(ctx.Err(), unavailable)
	}
	fn, err := vm.RunProgramContext(run, operationRunner)
	if err != nil {
		return "", cmp.Or(ctx.Err(), unavailable)
	}
	var scope map[string]json.RawMessage
	if strings.Contains(options, "{{") {
		scope = map[string]json.RawMessage{}
		for _, match := range operationRef.FindAllStringSubmatch(options, -1) {
			name := match[1]
			if raw := data[name]; raw != "" && scope[name] == nil {
				scope[name] = json.RawMessage(raw)
			}
		}
	}
	input, err := json.Marshal(scope)
	if err != nil {
		return "", cmp.Or(ctx.Err(), unavailable)
	}
	promise, err := fn.CallContext(run, module, my.id, options, string(input))
	if err != nil {
		return "", cmp.Or(ctx.Err(), unavailable)
	}
	result, err := promise.Await(run)
	if err != nil || ctx.Err() != nil {
		return "", cmp.Or(ctx.Err(), unavailable)
	}
	if src != "" {
		if !result.IsString() || !operationID.MatchString(result.String()) {
			return "", unavailable
		}
		my.id, my.source = result.String(), src
		return "", nil
	}
	if result.IsNull() {
		return "", rejectedOperation
	}
	if !result.IsString() {
		return "", unavailable
	}
	output := result.String()
	if len(output) > 64<<10 || !json.Valid([]byte(output)) {
		return "", unavailable
	}
	return output, nil
}

func operationFromPackage(ctx context.Context, m *packageManifest, raw []byte, hash string) (*operationModule, error) {
	if m.Extension.Type != "operation" || !m.Extension.Sandbox.Enabled {
		return nil, nil
	}
	if len(m.Extension.Sandbox.RequestedScopes) > 0 {
		return nil, unavailable
	}
	var path struct{ API string }
	if json.Unmarshal(m.Extension.Path, &path) != nil || path.API == "" {
		return nil, unavailable
	}
	if module, ok := operationModules.Get(hash); ok {
		return module, nil
	}
	var source []byte
	err := walkPackage(raw, func(name string, size int64, r io.Reader) error {
		if name != strings.TrimPrefix(path.API, "./") {
			return nil
		}
		if size > 1<<20 {
			return unavailable
		}
		var err error
		source, err = io.ReadAll(r)
		return err
	})
	if err != nil || len(source) == 0 {
		return nil, unavailable
	}
	module := new(operationModule)
	if _, err := module.invoke(ctx, string(source), "", nil); err != nil {
		return nil, err
	}
	operationModules.Add(hash, module)
	return module, nil
}

func loadOperation(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant, hash string) (*operationModule, error) {
	if module, ok := operationModules.Get(hash); ok {
		return module, nil
	}
	rows, err := r.QueryContext(ctx, "SELECT payload FROM app_extension_packages WHERE tenant_id="+d.Bind(1)+" AND archive_hash="+d.Bind(2), tenant, hash)
	if err != nil {
		return nil, err
	}
	var raw []byte
	defer rows.Close()
	if !rows.Next() || rows.Scan(&raw) != nil || digest(raw) != hash {
		return nil, unavailable
	}
	m, err := readManifest(raw)
	if err != nil {
		return nil, err
	}
	return operationFromPackage(ctx, m, raw, hash)
}

// A whole placeholder preserves JSON types. Embedded placeholders produce text.
var operationRunner = func() *js.Program {
	p, err := js.Compile("handler", `(async ({default: op},id,raw,input) => {
 if (!op || typeof op.id !== "string" || typeof op.handler !== "function") throw Error()
 if (!id) return op.id
 if (id !== op.id) throw Error()
 let options = JSON.parse(raw)
 const scope = JSON.parse(input)
 if (scope) {
   const read = path => path.replace(/\[(\d+)\]/g, '.$1').split('.').reduce(
     (item,key) => item != null && Object.hasOwn(item,key) ? item[key] : undefined, scope)
   function render(v) {
     if (typeof v === 'string') {
       const raw = v.match(/^\{\{\s*([^}\s]+)\s*\}\}$/)
       if (raw) {
         const value = read(raw[1])
         return value === undefined ? 'undefined' : value
       }
       return v.replace(/\{\{\s*([^}\s]+)\s*\}\}/g, (_,path) => {
         const value = read(path)
         return typeof value === 'object' ? JSON.stringify(value) : String(value)
       })
     }
     if (v && typeof v === 'object') for (const k of Object.keys(v)) v[k] = render(v[k])
     return v
   }
   options = render(options)
 }
 let result
 try {result = await op.handler(options)} catch {return null}
 return JSON.stringify(result ?? null)
})`, js.WithStrict())
	if err != nil {
		panic(err)
	}
	return p
}()
