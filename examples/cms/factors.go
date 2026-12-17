package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"image/png"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

type accountLinks []string

func (my accountLinks) choose(value any) (string, error) {
	if value == nil && len(my) > 0 {
		return my[0], nil
	}
	if link, ok := value.(string); ok && slices.Contains(my, link) {
		return link, nil
	}
	return "", unavailable
}

type security struct {
	cipher.AEAD
	inviteURLs, registerURLs accountLinks
	smtp, publicURL          string
	registration             bool
	wake, notices            mailWake
}

func validateAccountURL(link string) error {
	u, e := url.Parse(link)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(link, "#\\") || u.String() != link {
		return errors.New("invalid account URL")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && !(local && u.Scheme == "http") {
		return errors.New("account links require HTTPS outside localhost")
	}
	return nil
}

func newSecurity(path string) (security, error) {
	key := make([]byte, 32)
	rand.Read(key)
	if path != ":memory:" {
		file := path + ".key"
		f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			key, err = os.ReadFile(file)
		} else if err == nil {
			_, err = f.Write(key)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			return security{}, err
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return security{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	port := os.Getenv("CMS_SMTP_PORT")
	if port != "" {
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return security{}, errors.New("invalid SMTP port")
		}
		port = "127.0.0.1:" + port
	}
	sec := security{AEAD: aead, smtp: port, wake: make(mailWake, 1)}
	if port != "" {
		sec.notices = make(mailWake, 1)
		if link := os.Getenv("CMS_PUBLIC_URL"); link != "" {
			if err := validateAccountURL(link); err != nil {
				return security{}, err
			}
			sec.publicURL = strings.TrimRight(link, "/") + "/"
		}
	}
	for name, dest := range map[string]*accountLinks{"CMS_INVITE_URLS": &sec.inviteURLs, "CMS_REGISTER_URLS": &sec.registerURLs} {
		raw := os.Getenv(name)
		if raw == "" {
			continue
		}
		if port == "" || os.Getenv("CMS_ADMIN_TOKEN") == "" {
			return security{}, errors.New("account links require SMTP and admin token")
		}
		links := strings.Fields(raw)
		if len(links) == 0 {
			return security{}, errors.New("missing account URL")
		}
		*dest = links
		for _, link := range links {
			if err := validateAccountURL(link); err != nil {
				return security{}, err
			}
		}
	}
	mode := os.Getenv("CMS_REGISTER_MODE")
	if (mode == "verify") != (len(sec.registerURLs) > 0) {
		return security{}, errors.New("CMS_REGISTER_URLS required only for verification")
	}
	if mode == "" {
		return sec, err
	}
	if (mode != "verify" && mode != "direct") || os.Getenv("CMS_ADMIN_TOKEN") == "" {
		return security{}, errors.New("registration requires verify or direct mode and admin token")
	}
	sec.registration = true
	return sec, err
}

func (my security) seal(scope, value string) string {
	return base64.RawURLEncoding.EncodeToString(my.Seal(nil, nil, []byte(value), []byte(scope)))
}

func (my security) open(scope, value string) (string, error) {
	buf, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return "", unavailable
	}
	plain, err := my.Open(nil, nil, buf, []byte(scope))
	return string(plain), err
}

// 只接受当前时间片及相邻时间片。用数据库条件更新阻止并发重用。
func checkCode(secret, code string) (int64, error) {
	if len(code) != 6 {
		return 0, unavailable
	}
	now := time.Now().Unix() / 30
	for _, step := range []int64{now, now - 1, now + 1} {
		expected, err := totp.GenerateCode(secret, time.Unix(step*30, 0))
		if err == nil && subtle.ConstantTimeCompare([]byte(code), []byte(expected)) == 1 {
			return step, nil
		}
	}
	return 0, unavailable
}

func (my security) consume(ctx context.Context, r engine.Runner, d catalog.Dialect, id, encrypted, code string) error {
	secret, err := my.open("factor:"+id, encrypted)
	if err != nil {
		return unavailable
	}
	step, err := checkCode(secret, code)
	if err != nil {
		return err
	}
	b := d.Bind
	res, err := r.ExecContext(ctx, "UPDATE app_accounts SET otp_step="+b(1)+" WHERE id="+b(2)+" AND otp_secret="+b(3)+" AND otp_step<"+b(4)+" AND status='active'", step, id, encrypted, step)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return unavailable
	}
	return nil
}

func (my security) generate(ctx context.Context, r engine.Runner, d catalog.Dialect, who session, password string) (any, error) {
	rows, err := r.QueryContext(ctx, "SELECT email,password_hash FROM app_accounts WHERE id="+d.Bind(1)+" AND otp_secret IS NULL AND status='active'", who.id)
	if err != nil {
		return nil, err
	}
	var email, hash string
	if rows.Next() {
		err = rows.Scan(&email, &hash)
	} else {
		err = unavailable
	}
	rows.Close()
	if err != nil || len(password) > 72 || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, unavailable
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "gql2sql", AccountName: email})
	if err != nil {
		return nil, err
	}
	img, err := key.Image(256, 256)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err = png.Encode(&buf, img); err != nil {
		return nil, err
	}
	ticket := my.seal("enroll:"+who.hash, strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)+":"+key.Secret())
	return map[string]any{"secret": key.Secret(), "ticket": ticket, "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())}, nil
}

func (my security) enable(ctx context.Context, r engine.Runner, d catalog.Dialect, who session, ticket, code string) error {
	value, err := my.open("enroll:"+who.hash, ticket)
	if err != nil {
		return unavailable
	}
	until, secret, _ := strings.Cut(value, ":")
	expires, err := strconv.ParseInt(until, 10, 64)
	if err != nil || expires <= time.Now().Unix() {
		return unavailable
	}
	step, err := checkCode(secret, code)
	if err != nil {
		return err
	}
	b := d.Bind
	res, err := r.ExecContext(ctx, "UPDATE app_accounts SET otp_secret="+b(1)+",otp_step="+b(2)+" WHERE id="+b(3)+" AND otp_secret IS NULL AND status='active'", my.seal("factor:"+who.id, secret), step, who.id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return unavailable
	}
	return nil
}

var enrollment = gql.NewObject(gql.ObjectConfig{Name: "FactorEnrollment", Fields: gql.Fields{
	"secret": {Type: gql.NewNonNull(gql.String)}, "ticket": {Type: gql.NewNonNull(gql.String)}, "qr": {Type: gql.NewNonNull(gql.String)},
}})
