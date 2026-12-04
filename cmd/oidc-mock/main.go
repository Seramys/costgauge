package main

// 本地 OIDC mock IdP，用于端到端验证 meterd 的 SSO 流程。
// 生产环境换成 Keycloak / Auth0，只需要改 authorize/token/jwks 三个地址。
//
// 与 Meter 客户端对齐的安全特性：
//   - state / nonce 原样回填进 id_token 的 nonce claim；
//   - PKCE S256：code_challenge 校验，code_verifier 错了不发 token；
//   - groups claim（meter-admins → admin 角色，用于验证 RoleGroups 映射）。
import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	key *rsa.PrivateKey
	kid = "mock-key-1"
	// issued 记住 authorize 发出的 code → challenge/nonce，token 端校验。
	issued = map[string]struct {
		Challenge string
		Nonce     string
	}{}
)

func main() {
	var err error
	key, err = rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	addr := "127.0.0.1:8888"
	if v := os.Getenv("MOCK_OIDC_ADDR"); v != "" {
		addr = v
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		redirect := q.Get("redirect_uri")
		if redirect == "" {
			http.Error(w, "redirect_uri required", 400)
			return
		}
		code := "mock-code-" + fmt.Sprint(time.Now().UnixNano())
		issued[code] = struct {
			Challenge string
			Nonce     string
		}{Challenge: q.Get("code_challenge"), Nonce: q.Get("nonce")}
		u := redirect + "?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(q.Get("state"))
		http.Redirect(w, r, u, http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.Form.Get("code")
		rec, ok := issued[code]
		if !ok || code == "" {
			http.Error(w, "unknown code", 400)
			return
		}
		delete(issued, code) // 授权码一次性
		verifier := r.Form.Get("code_verifier")
		if rec.Challenge != "" {
			sum := sha256.Sum256([]byte(verifier))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != rec.Challenge {
				http.Error(w, "PKCE verification failed", 400)
				return
			}
		}
		now := time.Now()
		claims := map[string]any{
			"iss":    "http://" + addr,
			"aud":    "meter-cli",
			"sub":    "u-alice",
			"email":  "alice@example.com",
			"name":   "Alice",
			"groups": []string{"meter-admins", "platform-eng"},
			"iat":    now.Unix(),
			"exp":    now.Add(time.Hour).Unix(),
		}
		if rec.Nonce != "" {
			claims["nonce"] = rec.Nonce
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_token":     sign(claims),
			"access_token": "mock-access",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256", "n": n, "e": e,
		}}})
	})
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + addr
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": base, "authorization_endpoint": base + "/authorize",
			"token_endpoint": base + "/token", "jwks_uri": base + "/jwks",
		})
	})
	fmt.Printf("mock OIDC IdP · http://%s\n", addr)
	fmt.Printf("  groups: meter-admins(→admin), platform-eng · PKCE S256 + nonce 已启用\n")
	if strings.Contains(addr, ":0") {
		// 便于测试时随机端口（:0 会让内核分配），打印真实地址。
		fmt.Fprintln(os.Stderr, "随机端口暂不支持，请显式指定 MOCK_OIDC_ADDR")
		os.Exit(1)
	}
	if err := http.ListenAndServe(addr, mux); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func sign(claims map[string]any) string {
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid}
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	enc := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	input := enc(h) + "." + enc(c)
	sum := sha256.Sum256([]byte(input))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return input + "." + enc(sig)
}
