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
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connection"
	"github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/connectors/database/v1/databaseops"
	contractspb "github.com/HaikeiLabs/kei-connector-contracts/gen/go/kei/contracts/v1"
)

// snowflakeJWTLifetime stays under Snowflake's one-hour maximum.
const snowflakeJWTLifetime = 59 * time.Minute

// snowflakeKeyPair is the key_pair setup field of the database connector's
// snowflake_key_pair connection.
type snowflakeKeyPair struct {
	Account    string `json:"account"`
	User       string `json:"user"`
	Role       string `json:"role"`
	Warehouse  string `json:"warehouse"`
	Database   string `json:"database"`
	PrivateKey string `json:"private_key"`
}

// parseSnowflakeKeyPair reads the key-pair document. Errors name the
// missing or malformed key, never a value.
func parseSnowflakeKeyPair(doc string) (snowflakeKeyPair, *rsa.PrivateKey, error) {
	var kp snowflakeKeyPair
	if err := json.Unmarshal([]byte(doc), &kp); err != nil {
		return kp, nil, errors.New("key_pair is not a JSON object")
	}
	for name, v := range map[string]string{"account": kp.Account, "user": kp.User, "private_key": kp.PrivateKey} {
		if strings.TrimSpace(v) == "" {
			return kp, nil, fmt.Errorf("key_pair has no %s", name)
		}
	}
	block, _ := pem.Decode([]byte(kp.PrivateKey))
	if block == nil {
		return kp, nil, errors.New("key_pair private_key is not PEM")
	}
	var key any
	var err error
	switch block.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	default:
		return kp, nil, fmt.Errorf("key_pair private_key has PEM type %q, want an unencrypted PRIVATE KEY", block.Type)
	}
	if err != nil {
		return kp, nil, errors.New("key_pair private_key does not parse")
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return kp, nil, errors.New("key_pair private_key is not an RSA key")
	}
	return kp, rsaKey, nil
}

// snowflakeAccountClaim is the account part of the JWT claims: upper-cased,
// and for a legacy account locator with a region ("xy12345.us-east-2") only
// the locator.
func snowflakeAccountClaim(account string) string {
	a := strings.ToUpper(strings.TrimSpace(account))
	if i := strings.IndexByte(a, '.'); i >= 0 {
		a = a[:i]
	}
	return a
}

// mintSnowflakeJWT signs a key-pair JWT (RS256): iss is
// ACCOUNT.USER.SHA256:<base64 SHA-256 of the public key's DER>, sub is
// ACCOUNT.USER.
func mintSnowflakeJWT(kp snowflakeKeyPair, key *rsa.PrivateKey, now time.Time) (string, error) {
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", errors.New("cannot encode the public key")
	}
	fp := sha256.Sum256(pubDER)
	sub := snowflakeAccountClaim(kp.Account) + "." + strings.ToUpper(strings.TrimSpace(kp.User))
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": sub + ".SHA256:" + base64.StdEncoding.EncodeToString(fp[:]),
		"sub": sub,
		"iat": now.Unix(),
		"exp": now.Add(snowflakeJWTLifetime).Unix(),
	})
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("cannot sign the JWT")
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// runDatabase runs the database connector's request file. Only the
// snowflake_key_pair connection runs in drift: the DSN engines are proven by
// the Database testenv job against containers.
func runDatabase(env adapterEnv) {
	if env.cred.Kind != contractspb.ConnectionKind_CONNECTION_KIND_KEY_PAIR_JWT || env.cred.Engine != "snowflake" {
		env.rep.err(env.connID, env.connID+".connect", errors.New("drift runs the database connector over snowflake_key_pair only; DSN engines run in the Database testenv job"))
		return
	}
	kp, key, err := parseSnowflakeKeyPair(env.cred.Value)
	if err != nil {
		env.rep.err(env.connID, env.connID+".connect", err)
		return
	}
	token, err := mintSnowflakeJWT(kp, key, time.Now())
	if err != nil {
		env.rep.err(env.connID, env.connID+".connect", err)
		return
	}
	env.rep.creds = append(env.rep.creds, token)
	base := env.base
	if base == "" {
		base = "https://" + strings.ToLower(strings.TrimSpace(kp.Account)) + ".snowflakecomputing.com"
	}
	conn, err := connection.NewSnowflakeSQL(connection.SnowflakeConfig{
		BaseURL:   base,
		Token:     func(context.Context) (string, error) { return token, nil },
		Role:      kp.Role,
		Warehouse: kp.Warehouse,
		Database:  kp.Database,
		Client:    env.client,
	})
	if err != nil {
		env.rep.err(env.connID, env.connID+".connect", err)
		return
	}
	env.sqlEnvelope = true
	runOps(env, databaseOps(conn))
}

// databaseOps maps every database READ operation id to its generated call.
func databaseOps(conn connection.SQL) map[string]opFunc {
	q := databaseops.New(conn)
	return map[string]opFunc{
		"database.query.run": opOf(q.RunQuery),
	}
}
