package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"runtime"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	js "github.com/buke/quickjs-go"
	lru "github.com/hashicorp/golang-lru/v2"
)

// Cache only bytecode compiled here, never bytecode supplied by a package.
// Each invocation owns a new runtime, including all module state.
type operationModule struct {
	id   string
	code []byte
}

var operationID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
var operationModules, _ = lru.New[string, *operationModule](16)
var operationRef = regexp.MustCompile(`\{\{\s*(\$last|\$trigger|\$accountability|[A-Za-z0-9_]+)[.}\s\[]`)
var rejectedOperation = errors.New("operation rejected")

func (my *operationModule) invoke(ctx context.Context, src, options string, data map[string]string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	rt := js.NewRuntime(js.WithMemoryLimit(32<<20), js.WithMaxStackSize(512<<10), js.WithCanBlock(false), js.WithModuleImport(false), js.WithExecuteTimeout(1))
	if rt == nil {
		return "", unavailable
	}
	defer rt.Close()
	vm := rt.NewBareContext()
	if vm == nil {
		return "", unavailable
	}
	defer vm.Close()
	if src != "" {
		code, err := vm.Compile(src, js.EvalFlagModule(true), js.EvalFileName("operation"))
		if err != nil {
			return "", unavailable
		}
		my.code = code
	}
	loaded := vm.LoadModuleBytecode(my.code)
	defer loaded.Free()
	if loaded.IsException() {
		return "", unavailable
	}
	register := vm.Eval(`import op from 'operation'
 if (!op || typeof op.id!=='string'||typeof op.handler!=='function') throw Error()
 globalThis.operationID=op.id
 globalThis.runOperation=async options=>{
 let result
 try{result=await op.handler(options)}catch{return null}
 return JSON.stringify(result??null)
 }`, js.EvalFlagModule(true), js.EvalAwait(true))
	defer register.Free()
	if register.IsException() {
		return "", unavailable
	}
	key := vm.Globals().Get("operationID")
	defer key.Free()
	if !key.IsString() || !operationID.MatchString(key.String()) {
		return "", unavailable
	}
	if src != "" {
		my.id = key.String()
		return "", ctx.Err()
	}
	if key.String() != my.id {
		return "", unavailable
	}
	arg := vm.ParseJSON(options)
	if arg.IsException() {
		arg.Free()
		return "", unavailable
	}
	vm.Globals().Set("options", arg)
	if strings.Contains(options, "{{") {
		// Only transfer referenced steps. Never interpolate values into JS source.
		scope := vm.NewObject()

		seen := map[string]bool{}
		for _, match := range operationRef.FindAllStringSubmatch(options, -1) {
			name := match[1]
			raw := data[name]
			if raw == "" || seen[name] {
				continue
			}
			seen[name] = true
			value := vm.ParseJSON(raw)
			if value.IsException() {
				scope.Free()
				value.Free()
				return "", unavailable
			}
			scope.Set(name, value)
		}
		vm.Globals().Set("scope", scope)
		mapped := vm.Eval(renderOptions)
		defer mapped.Free()
		if mapped.IsException() {
			return "", unavailable
		}
	}
	result := vm.Eval("runOperation(options)", js.EvalAwait(true))
	defer result.Free()
	if err := ctx.Err(); err != nil {
		return "", err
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
const renderOptions = `{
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
 delete globalThis.scope
}`
