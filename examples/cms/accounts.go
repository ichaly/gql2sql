package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/time/rate"
)

func digest[T string | []byte](token T) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var unavailable = errors.New("account unavailable")

func newToken() string { return "gqs." + rand.Text() }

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
		cfg.Actions[name] = engine.Action{Resource: "AppAccount", Type: out, Args: params, Run: run}
	}
	issue := func(ctx context.Context, r engine.Runner, id, kind string) (string, error) {
		token := newToken()
		_, err := r.ExecContext(ctx, "INSERT INTO app_sessions(digest,account_id,kind,expires) VALUES("+strings.Join([]string{b(1), b(2), b(3), b(4)}, ",")+")", digest(token), id, kind, time.Now().Add(12*time.Hour).Unix())
		return token, err
	}
	register("inviteUser", []string{"email", "name", "role"}, gql.String, func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		email := strings.ToLower(strings.TrimSpace(a["email"].(string)))
		addr, err := mail.ParseAddress(email)
		name := strings.TrimSpace(a["name"].(string))
		if err != nil || addr.Address != email || len(email) > 254 || len(name) > 80 || name == "" {
			return nil, unavailable
		}
		id := rand.Text()
		_, err = r.ExecContext(ctx, "INSERT INTO app_accounts(id,tenant_id,name,email,role) VALUES("+strings.Join([]string{b(1), b(2), b(3), b(4), b(5)}, ",")+")", id, g.Tenant, name, email, a["role"])
		if err != nil {
			return nil, err
		}
		return issue(ctx, r, id, "invite")
	})
	setPassword := func(ctx context.Context, r engine.Runner, id, prior, password string, reset bool) (any, error) {
		if len(password) < 12 || len(password) > 72 {
			return nil, unavailable
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		predicate := "password_hash IS NULL"
		args := []any{string(hash), id}
		if reset {
			predicate = "password_hash IS NOT NULL"
		} else if prior != "" {
			predicate = "password_hash=" + b(3)
			args = append(args, prior)
		}
		result, err := r.ExecContext(ctx, "UPDATE app_accounts SET password_hash="+b(1)+" WHERE id="+b(2)+" AND status='active' AND "+predicate, args...)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		if _, err = r.ExecContext(ctx, "DELETE FROM app_sessions WHERE account_id="+b(1), id); err != nil {
			return nil, err
		}
		if reset {
			return true, nil
		}
		return issue(ctx, r, id, "session")
	}
	register("acceptInvite", []string{"code", "password"}, gql.String, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		who, err := lookupSession(ctx, r, d, digest(a["code"].(string)), "invite")
		if err != nil || who.id == "" {
			return nil, unavailable
		}
		return setPassword(ctx, r, who.id, "", a["password"].(string), false)
	})
	register("refreshSession", nil, gql.String, func(ctx context.Context, r engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		who := ctx.Value(identity{}).(session)
		result, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE digest="+b(1)+" AND account_id="+b(2)+" AND kind='session' AND expires>"+b(3), who.hash, who.id, time.Now().Unix())
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		return issue(ctx, r, who.id, "session")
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
		return issue(ctx, r, id, "session")
	})
	if sec.smtp != "" {
		register("passwordRequest", []string{"email"}, gql.Boolean, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
			email := strings.ToLower(strings.TrimSpace(a["email"].(string)))
			if len(email) > 254 || !allow("reset:"+email, time.Minute, 2) {
				return true, nil
			}
			return true, sec.queueReset(ctx, r, d, email)
		})
		register("passwordReset", []string{"code", "password"}, gql.Boolean, func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
			who, err := lookupSession(ctx, r, d, digest(a["code"].(string)), "reset")
			if err != nil || who.id == "" {
				return nil, unavailable
			}
			result, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE digest="+b(1)+" AND kind='reset'", who.hash)
			if err != nil {
				return nil, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return nil, unavailable
			}
			return setPassword(ctx, r, who.id, "", a["password"].(string), true)
		})
	}
	cfg.Queries["twoFactorEnabled"] = engine.Action{Resource: "AppAccount", Type: gql.NewNonNull(gql.Boolean), Run: func(ctx context.Context, _ engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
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
			return issue(ctx, r, who.id, "session")
		})
	}
	register("logout", nil, gql.Boolean, func(ctx context.Context, r engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		_, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE digest="+b(1), ctx.Value(identity{}).(session).hash)
		return true, err
	})
}

func lookupSession(ctx context.Context, r engine.Runner, d catalog.Dialect, hash, kind string) (session, error) {
	b := d.Bind
	rows, err := r.QueryContext(ctx, "SELECT a.id,a.tenant_id,a.role,(a.otp_secret IS NOT NULL) FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE s.digest="+b(1)+" AND s.kind="+b(2)+" AND s.expires>"+b(3)+" AND a.status='active'", hash, kind, time.Now().Unix())
	if err != nil {
		return session{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		return session{}, rows.Err()
	}
	who := session{hash: hash}
	err = rows.Scan(&who.id, &who.tenant, &who.role, &who.factor)
	return who, err
}
