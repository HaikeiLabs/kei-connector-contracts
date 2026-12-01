// Copyright 2026 Haikei Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const snowflakeManifest = `{
  "schema": "kei.connector-manifest/v1",
  "contracts_version": "v0.21.1",
  "connectors": [
    {
      "id": "database",
      "connections": [
        {"name": "dsn", "kind": "sql_dsn", "auth_method": "secret_ref", "account_model": "shared",
         "setup_fields": [{"name": "dsn", "type": "string", "secret": true}]},
        {"name": "snowflake_key_pair", "kind": "key_pair_jwt", "auth_method": "service_principal_key",
         "account_model": "shared", "engine": "snowflake",
         "setup_fields": [{"name": "key_pair", "type": "string", "secret": true}]}
      ],
      "capabilities": [{"id": "database.query.run", "class": "read"}]
    }
  ]
}`

const snowflakeRequests = `{"requests": [{"op": "database.query.run", "args": {
  "dialect": "DIALECT_SNOWFLAKE",
  "sql": "SELECT ID, NAME FROM SYNTHETIC_ACCOUNTS ORDER BY ID LIMIT 5",
  "max_rows": 5
}}]}`

const snowflakeOKBody = `{"statementHandle":"h","resultSetMetaData":{"rowType":[
  {"name":"ID","type":"fixed","precision":38,"scale":0},{"name":"NAME","type":"text"}],
  "partitionInfo":[{"rowCount":2}]},
  "data":[["9007199254740993","kei-sandbox one"],["1",null]]}`

// syntheticKeyPair returns a fresh key-pair document and its public key.
func syntheticKeyPair(t *testing.T) (string, *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(map[string]string{
		"account":     "synthetic-acct",
		"user":        "kei_drift",
		"role":        "KEI_DRIFT_READER",
		"warehouse":   "KEI_DRIFT_WH",
		"database":    "KEI_SANDBOX",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	return string(doc), &key.PublicKey
}

func writeSnowflakeFiles(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(snowflakeManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	requestsDir := filepath.Join(dir, "drift")
	if err := os.MkdirAll(requestsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(requestsDir, "database.json"), []byte(snowflakeRequests), 0o600); err != nil {
		t.Fatal(err)
	}
	return manifestPath, requestsDir
}

// verifyJWT checks the RS256 signature and the Snowflake key-pair claims.
func verifyJWT(t *testing.T, token string, pub *rsa.PublicKey) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Errorf("token has %d parts", len(parts))
		return
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Errorf("signature: %v", err)
		return
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		t.Errorf("signature does not verify: %v", err)
	}
	var hdr map[string]string
	raw, _ := base64.RawURLEncoding.DecodeString(parts[0])
	_ = json.Unmarshal(raw, &hdr)
	if hdr["alg"] != "RS256" || hdr["typ"] != "JWT" {
		t.Errorf("header = %v", hdr)
	}
	var claims struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}
	raw, _ = base64.RawURLEncoding.DecodeString(parts[1])
	_ = json.Unmarshal(raw, &claims)
	pubDER, _ := x509.MarshalPKIXPublicKey(pub)
	fp := sha256.Sum256(pubDER)
	wantIss := "SYNTHETIC-ACCT.KEI_DRIFT.SHA256:" + base64.StdEncoding.EncodeToString(fp[:])
	if claims.Iss != wantIss || claims.Sub != "SYNTHETIC-ACCT.KEI_DRIFT" {
		t.Errorf("claims iss=%q sub=%q, want iss=%q", claims.Iss, claims.Sub, wantIss)
	}
	if life := claims.Exp - claims.Iat; life <= 0 || life > int64(time.Hour/time.Second) {
		t.Errorf("token lifetime %ds, want (0, 3600]", life)
	}
}

func TestSnowflakeDriftPassesThroughSQLAPI(t *testing.T) {
	manifestPath, requestsDir := writeSnowflakeFiles(t)
	keyPair, pub := syntheticKeyPair(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/statements" {
			t.Errorf("path = %s", r.URL.Path)
		}
		verifyJWT(t, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), pub)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["role"] != "KEI_DRIFT_READER" || body["warehouse"] != "KEI_DRIFT_WH" || body["database"] != "KEI_SANDBOX" {
			t.Errorf("statement context = %v", body)
		}
		_, _ = w.Write([]byte(snowflakeOKBody))
	}))
	defer srv.Close()

	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: manifestPath,
		RequestsDir:  requestsDir,
		Env:          map[string]string{"KEI_SANDBOX_SNOWFLAKE_KEY_PAIR": keyPair},
		BaseURLs:     map[string]string{"database": srv.URL},
		Require:      []string{"database"},
		Out:          &out,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "PASS database.query.run") {
		t.Fatalf("output missing PASS line:\n%s", out.String())
	}
}

func TestSnowflakeEnvelopeDriftIsReported(t *testing.T) {
	manifestPath, requestsDir := writeSnowflakeFiles(t)
	keyPair, _ := syntheticKeyPair(t)
	// The SQL API started returning numbers instead of strings.
	srv := newFixtureServer(t, `{"resultSetMetaData":{"rowType":[{"name":"ID","type":"fixed","scale":0}]},"data":[[1]]}`)
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: manifestPath,
		RequestsDir:  requestsDir,
		Env:          map[string]string{"KEI_SANDBOX_SNOWFLAKE_KEY_PAIR": keyPair},
		BaseURLs:     map[string]string{"database": srv.URL},
		Out:          &out,
	})
	if code != 1 || !strings.Contains(out.String(), "DRIFT database.query.run") {
		t.Fatalf("exit = %d, want 1 with a DRIFT line; output:\n%s", code, out.String())
	}
}

func TestSnowflakeKeyPairAndTokenAreNeverPrinted(t *testing.T) {
	manifestPath, requestsDir := writeSnowflakeFiles(t)
	keyPair, _ := syntheticKeyPair(t)
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"JWT token is invalid: ` + seen + `"}`))
	}))
	defer srv.Close()
	reportDir := t.TempDir()
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: manifestPath,
		RequestsDir:  requestsDir,
		Env:          map[string]string{"KEI_SANDBOX_SNOWFLAKE_KEY_PAIR": keyPair},
		BaseURLs:     map[string]string{"database": srv.URL},
		ReportDir:    reportDir,
		Out:          &out,
	})
	if code != 1 {
		t.Fatalf("exit = %d, want 1; output:\n%s", code, out.String())
	}
	var kp map[string]string
	_ = json.Unmarshal([]byte(keyPair), &kp)
	keyBody := strings.Split(kp["private_key"], "\n")[1]
	all := out.String()
	files, _ := os.ReadDir(reportDir)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(reportDir, f.Name()))
		all += string(b)
	}
	if seen == "" {
		t.Fatal("no request reached the server")
	}
	for name, secret := range map[string]string{"jwt": seen, "private key": keyBody} {
		if strings.Contains(all, secret) {
			t.Errorf("output carries the %s:\n%s", name, all)
		}
	}
}

func TestSnowflakeSecretEnvNameUsesTheEngine(t *testing.T) {
	var m manifest
	if err := json.Unmarshal([]byte(snowflakeManifest), &m); err != nil {
		t.Fatal(err)
	}
	names := secretEnvNames(m)
	for _, want := range []string{"KEI_SANDBOX_SNOWFLAKE_KEY_PAIR", "KEI_SANDBOX_DATABASE_DSN"} {
		if !names[want] {
			t.Errorf("secret env names %v lack %s", names, want)
		}
	}
	if names["KEI_SANDBOX_DATABASE_KEY_PAIR"] {
		t.Error("the snowflake key pair must not use the generic connector prefix")
	}
}

func TestSnowflakeSkipsWithoutCreds(t *testing.T) {
	manifestPath, requestsDir := writeSnowflakeFiles(t)
	var out strings.Builder
	code := Run(t.Context(), Options{ManifestPath: manifestPath, RequestsDir: requestsDir, Env: map[string]string{}, Out: &out})
	if code != 0 || !strings.Contains(out.String(), "SKIP database: no sandbox credentials") {
		t.Fatalf("exit = %d; output:\n%s", code, out.String())
	}
}

func TestSnowflakeMalformedKeyPairIsAnErrorWithoutValues(t *testing.T) {
	manifestPath, requestsDir := writeSnowflakeFiles(t)
	bad := `{"account":"synthetic-acct","user":"kei_drift","private_key":"not-a-pem-value-xyz"}`
	var out strings.Builder
	code := Run(t.Context(), Options{
		ManifestPath: manifestPath, RequestsDir: requestsDir,
		Env: map[string]string{"KEI_SANDBOX_SNOWFLAKE_KEY_PAIR": bad},
		Out: &out,
	})
	if code != 1 || !strings.Contains(out.String(), "ERROR") {
		t.Fatalf("exit = %d, want 1 with an ERROR line; output:\n%s", code, out.String())
	}
	if strings.Contains(out.String(), "not-a-pem-value-xyz") {
		t.Fatalf("output carries the key value:\n%s", out.String())
	}
}
