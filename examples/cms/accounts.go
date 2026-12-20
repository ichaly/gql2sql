package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/textfilter"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/time/rate"
)

func digest[T string | []byte](token T) string {
	// Avoid copying an entire data URL when converting it to bytes.
	if len(token) > 32<<10 {
		if s, ok := any(token).(string); ok {
			h := sha256.New()
			var buf [32 << 10]byte
			for len(s) > 0 {
				n := copy(buf[:], s)
				h.Write(buf[:n])
				s = s[n:]
			}
			return hex.EncodeToString(h.Sum(nil))
		}
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var unavailable = errors.New("account unavailable")

func newToken() string { return "gqs." + rand.Text() }

func accountInput(raw, name string) (string, string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if name = strings.TrimSpace(name); name == "" {
		name, _, _ = strings.Cut(email, "@")
	}

	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 || len(name) > 80 || name == "" {
		return "", "", unavailable
	}
	return email, name, nil
}

func passwordHash(password string) ([]byte, error) {
	if len(password) < 12 || len(password) > 72 {
		return nil, unavailable
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

func registerAccounts(cfg *engine.Config, d catalog.Dialect, sec security) {
	attempts, _ := lru.New[string, *rate.Limiter](1024)
	allow := func(key string, interval time.Duration, burst int) bool {
		limiter, ok := attempts.Get(key)
		if !ok {
			limiter = rate.NewLimiter(rate.Every(interval), burst)
			attempts.Add(key, limiter)
		}
		return limiter.Allow()
	}
	b := d.Bind
	register := func(name string, keys []string, out gql.Output, run func(context.Context, engine.Runner, engine.Grant, map[string]any) (any, error)) {
		params := gql.FieldConfigArgument{}
		for _, k := range keys {
			if strings.HasSuffix(k, "?") {
				params[strings.TrimSuffix(k, "?")] = &gql.ArgumentConfig{Type: gql.String}
			} else {
				params[k] = &gql.ArgumentConfig{Type: gql.NewNonNull(gql.String)}
			}
		}
		cfg.Actions[name] = engine.Action{Resource: "AppAccounts", Type: out, Args: params, Run: run}
	}
	issue := func(ctx context.Context, r engine.Runner, id string) (string, error) {
		token := newToken()
		_, err := r.ExecContext(ctx, "INSERT INTO app_sessions(digest,account_id,kind,expires) VALUES("+strings.Join([]string{b(1), b(2), b(3), b(4)}, ",")+")", digest(token), id, "session", time.Now().Add(12*time.Hour).Unix())
		return token, err
	}
	if len(sec.inviteURLs) > 0 {
		cfg.Actions["inviteUser"] = sec.invitation(d)
	}
	setPassword := func(ctx context.Context, r engine.Runner, id, prior, password string, reset bool) (any, error) {
		hash, err := passwordHash(password)
		if err != nil {
			return nil, err
		}
		predicate := "status='invited' AND password_hash IS NULL"
		args := []any{string(hash), id}
		if reset {
			predicate = "status='active' AND password_hash IS NOT NULL"
		} else if prior != "" {
			predicate = "status='active' AND password_hash=" + b(3)
			args = append(args, prior)
		}
		result, err := r.ExecContext(ctx, "UPDATE app_accounts SET status='active',password_hash="+b(1)+" WHERE id="+b(2)+" AND "+predicate, args...)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		if _, err = r.ExecContext(ctx, "DELETE FROM app_sessions WHERE account_id="+b(1), id); err != nil {
			return nil, err
		}
		if prior == "" {
			return true, nil
		}
		return issue(ctx, r, id)
	}
	for action, kind := range map[string]string{"acceptInvite": "invite", "passwordReset": "reset", "registerUserVerify": "register"} {
		if kind == "invite" && len(sec.inviteURLs) == 0 || kind == "reset" && sec.smtp == "" || kind == "register" && len(sec.registerURLs) == 0 {
			continue
		}
		args := []string{"code"}
		if kind != "register" {
			args = append(args, "password")
		}
		register(action, args, gql.NewNonNull(gql.Boolean), func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
			hash := digest(a["code"].(string))
			id, err := accountID(ctx, r, "SELECT account_id FROM app_sessions WHERE digest="+b(1)+" AND kind="+b(2)+" AND expires>"+b(3), hash, kind, time.Now().Unix())
			if err != nil || id == "" {
				return nil, unavailable
			}
			result, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE digest="+b(1)+" AND kind="+b(2)+" AND expires>"+b(3), hash, kind, time.Now().Unix())
			if err != nil {
				return nil, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return nil, unavailable
			}
			if kind == "register" {
				result, err := r.ExecContext(ctx, "UPDATE app_accounts SET status='active' WHERE id="+b(1)+" AND tenant_id='A' AND status='unverified'", id)
				if err != nil {
					return nil, err
				}
				if n, err := result.RowsAffected(); err != nil || n != 1 {
					return nil, unavailable
				}
				return true, nil
			}
			return setPassword(ctx, r, id, "", a["password"].(string), kind == "reset")
		})
	}
	register("refreshSession", nil, gql.String, func(ctx context.Context, r engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		result, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE digest="+b(1)+" AND account_id="+b(2)+" AND kind='session' AND expires>"+b(3), who.hash, who.id, time.Now().Unix())
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		return issue(ctx, r, who.id)
	})
	register("changePassword", []string{"current", "password"}, gql.String, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		password := a["password"].(string)
		current := []byte(a["current"].(string))
		if who.hash == "" || len(current) > 72 || a["current"] == a["password"] {
			return nil, unavailable
		}
		rows, err := r.QueryContext(ctx, "SELECT password_hash FROM app_accounts WHERE id="+b(1)+" AND status='active'", who.id)
		if err != nil {
			return nil, err
		}
		var prior string
		if rows.Next() {
			err = rows.Scan(&prior)
		} else {
			err = unavailable
		}
		rows.Close()
		if err != nil || bcrypt.CompareHashAndPassword([]byte(prior), current) != nil {
			return nil, unavailable
		}
		return setPassword(ctx, r, who.id, prior, password, false)
	})
	dummy, _ := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcrypt.DefaultCost)
	register("login", []string{"email", "password", "otp?"}, gql.String, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		email := strings.ToLower(strings.TrimSpace(a["email"].(string)))
		if len(email) > 254 || !allow("login:"+email, 10*time.Second, 10) {
			return nil, unavailable
		}
		rows, err := r.QueryContext(ctx, "SELECT id,password_hash,coalesce(otp_secret,'') FROM app_accounts WHERE email="+b(1)+" AND status='active' AND password_hash IS NOT NULL", email)
		if err != nil {
			return nil, err
		}
		var id, encrypted string
		hash := dummy
		if rows.Next() {
			err = rows.Scan(&id, &hash, &encrypted)
		} else {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return nil, err
		}
		pass := []byte(a["password"].(string))
		if len(pass) > 72 || bcrypt.CompareHashAndPassword(hash, pass) != nil || id == "" {
			return nil, unavailable
		}
		if encrypted != "" {
			code, _ := a["otp"].(string)
			if err := sec.consume(ctx, r, d, id, encrypted, code); err != nil {
				return nil, err
			}
		}
		return issue(ctx, r, id)
	})
	if !sec.registration {
		cfg.Discovery.Exclude = append(cfg.Discovery.Exclude, "app_registration_settings")
	} else {
		patterns, _ := lru.New[string, textfilter.Match](4)
		compile := func(pattern string) (textfilter.Match, error) {
			if compiled, ok := patterns.Get(pattern); ok {
				return compiled, nil
			}
			compiled, err := textfilter.Compile(pattern)
			if err == nil {
				patterns.Add(pattern, compiled)
			}
			return compiled, err
		}
		keys := []string{"email", "password", "lastName?", "firstName?"}
		writable := []string{"enabled", "email_filter", "default_role"}
		if len(sec.registerURLs) > 0 {
			keys = append(keys, "verificationUrl?")
			writable = append(writable, "verify_email")
		}
		cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{
			Table: "app_registration_settings", Operations: []string{"get", "update"}, Fields: append([]string{"id"}, writable...), Writable: writable,
			TextInputs: map[string]engine.TextInput{
				"email_filter": {Type: textfilter.Input(), Description: "匹配规范化后的自助注册邮箱。空对象表示不限。", Resolve: func(_ context.Context, _ engine.Runner, pattern string) (string, error) {
					_, err := compile(pattern)
					return pattern, err
				}}},
		})
		register("registerUser", keys, gql.NewNonNull(gql.Boolean), func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
			first, _ := a["firstName"].(string)
			last, _ := a["lastName"].(string)
			first, last = strings.TrimSpace(first), strings.TrimSpace(last)
			email, name, err := accountInput(a["email"].(string), last+" "+first)
			var link string
			if err == nil && len(sec.registerURLs) > 0 {
				link, err = sec.registerURLs.choose(a["verificationUrl"])
			}
			if err != nil {
				return nil, err
			}
			rows, err := r.QueryContext(ctx, "SELECT email_filter,default_role,verify_email FROM app_registration_settings WHERE id=1 AND tenant_id='A' AND enabled=1")
			if err != nil {
				return nil, unavailable
			}
			var pattern string
			var role *string
			var verify int
			ok := rows.Next() && rows.Scan(&pattern, &role, &verify) == nil
			if rows.Close() != nil || !ok {
				return nil, unavailable
			}
			if verify == 0 {
				if a["verificationUrl"] != nil {
					return nil, unavailable
				}
				link = ""
			}
			allowed, err := compile(pattern)
			if err != nil || !allowed(email) {
				return nil, unavailable
			}
			if !allow("register:"+email, time.Minute, 2) || !allow("register", time.Second, 10) {
				return true, nil
			}
			hash, err := passwordHash(a["password"].(string))
			if err != nil {
				return nil, err
			}
			return true, sec.registerAccount(ctx, r, d, registration{email: email, name: name, first: first, last: last, hash: string(hash), link: link, role: role})
		})
	}
	if sec.smtp != "" {
		register("passwordRequest", []string{"email"}, gql.Boolean, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
			email := strings.ToLower(strings.TrimSpace(a["email"].(string)))
			if len(email) > 254 || !allow("reset:"+email, time.Minute, 2) {
				return true, nil
			}
			return true, sec.queueReset(ctx, r, d, email)
		})
	}
	registerPreferences(cfg, d, sec.smtp != "")
	cfg.Queries["twoFactorEnabled"] = engine.Action{Resource: "AppAccounts", Type: gql.NewNonNull(gql.Boolean), Run: func(ctx context.Context, _ engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		return ctx.Value(identity{}).(session).factor, nil
	}}
	register("generateTwoFactorSecret", []string{"password"}, enrollment, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		if !allow("factor:"+who.id, 10*time.Second, 10) {
			return nil, unavailable
		}
		return sec.generate(ctx, r, d, who, a["password"].(string))
	})
	for name, keys := range map[string][]string{"enableTwoFactor": {"ticket", "otp"}, "disableTwoFactor": {"otp"}} {
		register(name, keys, gql.String, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
			who := ctx.Value(identity{}).(session)
			if !allow("factor:"+who.id, 10*time.Second, 10) {
				return nil, unavailable
			}
			code := a["otp"].(string)
			if name == "enableTwoFactor" {
				if err := sec.enable(ctx, r, d, who, a["ticket"].(string), code); err != nil {
					return nil, err
				}
			} else {
				rows, err := r.QueryContext(ctx, "SELECT otp_secret FROM app_accounts WHERE id="+b(1)+" AND otp_secret IS NOT NULL", who.id)
				if err != nil {
					return nil, err
				}
				var encrypted string
				if rows.Next() {
					err = rows.Scan(&encrypted)
				} else {
					err = unavailable
				}
				rows.Close()
				if err != nil {
					return nil, err
				}
				if err = sec.consume(ctx, r, d, who.id, encrypted, code); err != nil {
					return nil, err
				}
				if _, err = r.ExecContext(ctx, "UPDATE app_accounts SET otp_secret=NULL,otp_step=0 WHERE id="+b(1), who.id); err != nil {
					return nil, err
				}
			}
			if _, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE account_id="+b(1), who.id); err != nil {
				return nil, err
			}
			return issue(ctx, r, who.id)
		})
	}
	register("logout", nil, gql.Boolean, func(ctx context.Context, r engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		_, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE digest="+b(1), ctx.Value(identity{}).(session).hash)
		return true, err
	})
}

func lookupSession(ctx context.Context, r engine.Runner, d catalog.Dialect, hash string) (session, error) {
	b := d.Bind
	who, err := account(ctx, r, "JOIN app_sessions s ON a.id=s.account_id", "s.digest="+b(1)+" AND s.kind='session' AND s.expires>"+b(2), hash, time.Now().Unix())
	who.hash = hash
	return who, err
}

// Only store internal routes. Never persist a share token, draft or query string.
var workspacePage = regexp.MustCompile(`^/(?:~overview|~permissions|[a-zA-Z_][a-zA-Z_0-9]*(?:/[a-zA-Z0-9_-]+)?)$`)

func registerPreferences(cfg *engine.Config, d catalog.Dialect, mail bool) {
	b := d.Bind
	language := gql.NewNonNull(gql.NewEnum(gql.EnumConfig{Name: "AccountLanguage", Values: gql.EnumValueConfigMap{
		"zhCN": {Value: "zh-CN", Description: "简体中文"}, "enUS": {Value: "en-US", Description: "English"},
	}}))
	appearance := gql.NewNonNull(gql.NewEnum(gql.EnumConfig{Name: "AccountAppearance", Values: gql.EnumValueConfigMap{
		"inherit": {Value: "inherit", Description: "使用站点默认外观"}, "auto": {Value: "auto", Description: "跟随系统"}, "light": {Value: "light", Description: "浅色"}, "dark": {Value: "dark", Description: "深色"},
	}}))
	page := gql.NewNonNull(gql.String)
	fields := gql.Fields{
		"appearance": {Type: appearance}, "defaultAppearance": {Type: appearance, Description: "站点默认外观，未设置时跟随系统。"},
		"language": {Type: language}, "lastPage": {Type: page, Description: "上次访问的工作台路径，首次访问为空字符串。"},
	}
	colors := map[string]string{}
	for key := range themeKeys["theme_overrides"] {
		name := strcase.ToCamel(key)
		colors[key] = name
		fields[name] = &gql.Field{Type: gql.String, Description: "工作台配色，站点指定值优先于个人设置。"}
	}
	if mail {
		fields["emailNotifications"] = &gql.Field{Type: gql.NewNonNull(gql.Boolean), Description: "是否为新站内通知发送邮件，默认关闭。"}
	}
	prefs := gql.NewObject(gql.ObjectConfig{Name: "AccountPreferences", Fields: fields})
	// Keep preferences out of authentication and subscription ticks.
	scope := func(n int) string { return " WHERE id=" + b(n) + " AND tenant_id=" + b(n+1) + " AND status='active'" }
	query := `SELECT a.ui_language,a.last_page,a.email_notifications,a.ui_appearance,
 COALESCE(s.default_appearance,'auto'),a.theme_overrides,s.theme_overrides
 FROM (SELECT tenant_id,ui_language,last_page,email_notifications,ui_appearance,theme_overrides FROM app_accounts` + scope(1) + `) a
 LEFT JOIN app_site_settings s ON s.tenant_id=a.tenant_id`
	read := func(ctx context.Context, r engine.Runner, g engine.Grant, _ map[string]any) (any, error) {
		rows, err := r.QueryContext(ctx, query, ctx.Value(identity{}).(session).id, g.Tenant)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		if !rows.Next() {
			return nil, unavailable
		}
		var lang, path, mode, site string
		var enabled bool
		var personal, defaults []byte
		if err = rows.Scan(&lang, &path, &enabled, &mode, &site, &personal, &defaults); err != nil {
			return nil, err
		}
		result := map[string]any{"appearance": mode, "defaultAppearance": site, "language": lang, "lastPage": path, "emailNotifications": enabled}
		for _, raw := range [][]byte{personal, defaults} {
			if len(raw) == 0 {
				continue
			}
			var values map[string]*string
			if err := json.Unmarshal(raw, &values); err != nil {
				return nil, err
			}
			for key, name := range colors {
				if v := values[key]; v != nil {
					result[name] = *v
				}
			}
		}
		return result, nil
	}
	cfg.Queries["accountPreferences"] = engine.Action{Resource: "AppAccounts", Description: "当前邮箱账号的工作台偏好。", Type: gql.NewNonNull(prefs), Run: read}
	for _, field := range []struct {
		action, key, column, description string
		typ                              *gql.NonNull
	}{
		{"setAccountAppearance", "appearance", "ui_appearance", "设置当前邮箱账号的外观，inherit 恢复站点默认值。", appearance},
		{"setAccountLanguage", "language", "ui_language", "设置当前邮箱账号的工作台语言。", language},
		{"setEmailNotifications", "emailNotifications", "email_notifications", "仅设置当前邮箱账号的通知邮件，不影响站内收件箱。", gql.NewNonNull(gql.Boolean)},
		{"setLastPage", "lastPage", "last_page", "记录当前邮箱账号的工作台路径，空字符串清除记录。", page},
	} {
		if field.key == "emailNotifications" && !mail {
			continue
		}
		update := "UPDATE app_accounts SET " + field.column + "=" + b(1) + scope(2)
		cfg.Actions[field.action] = engine.Action{Resource: "AppAccounts", Description: field.description, Type: field.typ, Args: gql.FieldConfigArgument{field.key: {Type: field.typ}},
			Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
				value := a[field.key]
				if path, ok := value.(string); ok && field.key == "lastPage" && path != "" && (len(path) > 512 || !workspacePage.MatchString(path)) {
					return nil, unavailable
				}
				result, err := r.ExecContext(ctx, update, value, ctx.Value(identity{}).(session).id, g.Tenant)
				if err != nil {
					return nil, err
				}
				if n, err := result.RowsAffected(); err != nil {
					return nil, err
				} else if n == 0 {
					// MySQL reports zero changed rows for an idempotent write.
					current, err := read(ctx, r, g, nil)
					if err != nil || current.(map[string]any)[field.key] != value {
						return nil, unavailable
					}
				}
				return value, nil
			}}
	}
}
