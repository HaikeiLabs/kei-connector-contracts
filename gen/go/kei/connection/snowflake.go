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

package connection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Snowflake SQL API v2 defaults.
const (
	// DefaultSnowflakeStatementTimeout is the server-side statement timeout
	// sent when SnowflakeConfig.StatementTimeout is zero.
	DefaultSnowflakeStatementTimeout = 60 * time.Second
	// DefaultSnowflakePollInterval is the wait between status polls of a
	// statement the SQL API runs asynchronously (HTTP 202).
	DefaultSnowflakePollInterval = 500 * time.Millisecond

	snowflakeStatementsPath = "/api/v2/statements"
	snowflakeOpID           = "snowflake"
)

// SnowflakeConfig configures a Snowflake SQL API v2 connection (connection
// kind KEY_PAIR_JWT, engine snowflake).
type SnowflakeConfig struct {
	// BaseURL is the account URL, for example
	// https://<account_identifier>.snowflakecomputing.com.
	BaseURL string
	// Token returns a key-pair JWT for the service user. The caller mints it
	// from the released private key (harness side) and may cache and refresh
	// it; it is called once per HTTP request and never logged.
	Token func(ctx context.Context) (string, error)
	// Warehouse, Role, Database and Schema are the statement context. Empty
	// values are omitted, so the user's defaults apply.
	Warehouse, Role, Database, Schema string
	// Client sends every request: the connection makes no request except
	// through it.
	Client *http.Client
	// StatementTimeout is the server-side timeout (whole seconds); zero is
	// DefaultSnowflakeStatementTimeout.
	StatementTimeout time.Duration
	// PollInterval is the wait between polls of an asynchronous statement;
	// zero is DefaultSnowflakePollInterval.
	PollInterval time.Duration
}

// NewSnowflakeSQL builds a SQL connection that runs statements through the
// Snowflake SQL API v2. The API returns every cell as a string (or null), so
// NUMBER(38) values reach the contract without passing through a float64.
//
// Cells map to the database contract like this: a scale-0 FIXED value within
// ±2^53 is an int64 (a number), a larger one or a scaled FIXED is its decimal
// string; BOOLEAN is a bool; REAL is a float64; DATE, TIMESTAMP_NTZ,
// TIMESTAMP_LTZ and TIMESTAMP_TZ are time.Time in UTC (RFC 3339 strings in
// the response); every other type (TEXT, VARIANT, OBJECT, ARRAY, BINARY,
// TIME, ...) is its string.
func NewSnowflakeSQL(cfg SnowflakeConfig) (SQL, error) {
	if cfg.Token == nil {
		return nil, errors.New("connection: NewSnowflakeSQL: nil Token")
	}
	if cfg.Client == nil {
		return nil, errors.New("connection: NewSnowflakeSQL: nil *http.Client")
	}
	if cfg.BaseURL == "" {
		return nil, errors.New("connection: NewSnowflakeSQL: empty base URL")
	}
	base, err := parseBase(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if cfg.StatementTimeout <= 0 {
		cfg.StatementTimeout = DefaultSnowflakeStatementTimeout
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultSnowflakePollInterval
	}
	return &snowflakeConn{base: base, cfg: cfg}, nil
}

// snowflakeConn never prints its configuration: String, GoString and Format
// return a fixed value.
type snowflakeConn struct {
	base *url.URL
	cfg  SnowflakeConfig
}

func (s *snowflakeConn) String() string                { return "connection.Snowflake{}" }
func (s *snowflakeConn) GoString() string              { return s.String() }
func (s *snowflakeConn) Format(f fmt.State, verb rune) { _, _ = io.WriteString(f, s.String()) }

type snowflakeBinding struct {
	Type  string  `json:"type"`
	Value *string `json:"value"`
}

type snowflakeStatement struct {
	Statement  string                      `json:"statement"`
	Timeout    int64                       `json:"timeout"`
	Database   string                      `json:"database,omitempty"`
	Schema     string                      `json:"schema,omitempty"`
	Warehouse  string                      `json:"warehouse,omitempty"`
	Role       string                      `json:"role,omitempty"`
	Bindings   map[string]snowflakeBinding `json:"bindings,omitempty"`
	Parameters map[string]string           `json:"parameters"`
}

type snowflakeRowType struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Precision *int   `json:"precision"`
	Scale     *int   `json:"scale"`
}

// snowflakeResult is the part of the result envelope the connection reads.
// Unknown fields are ignored: providers add fields.
type snowflakeResult struct {
	StatementHandle   string `json:"statementHandle"`
	ResultSetMetaData *struct {
		RowType       []snowflakeRowType `json:"rowType"`
		PartitionInfo []json.RawMessage  `json:"partitionInfo"`
	} `json:"resultSetMetaData"`
	Data []json.RawMessage `json:"data"`
}

func (s *snowflakeConn) Query(ctx context.Context, query string, args []any, maxRows int64) ([]Column, [][]any, bool, error) {
	if maxRows <= 0 {
		return nil, nil, false, fmt.Errorf("connection: Query: maxRows must be positive, got %d", maxRows)
	}
	bindings, err := snowflakeBindings(args)
	if err != nil {
		return nil, nil, false, err
	}
	body, err := json.Marshal(snowflakeStatement{
		Statement:  query,
		Timeout:    int64(s.cfg.StatementTimeout / time.Second),
		Database:   s.cfg.Database,
		Schema:     s.cfg.Schema,
		Warehouse:  s.cfg.Warehouse,
		Role:       s.cfg.Role,
		Bindings:   bindings,
		Parameters: map[string]string{"MULTI_STATEMENT_COUNT": "1"},
	})
	if err != nil {
		return nil, nil, false, fmt.Errorf("connection: Query: encoding statement: %w", err)
	}
	status, respBody, err := s.do(ctx, http.MethodPost, snowflakeStatementsPath, nil, body)
	if err != nil {
		return nil, nil, false, err
	}
	res, err := decodeSnowflake(respBody)
	if err != nil {
		return nil, nil, false, err
	}
	for status == http.StatusAccepted {
		if res.StatementHandle == "" {
			return nil, nil, false, fmt.Errorf("connection: snowflake: asynchronous statement without a handle: %w", ErrDecode)
		}
		select {
		case <-ctx.Done():
			return nil, nil, false, fmt.Errorf("connection: snowflake: %w", ctx.Err())
		case <-time.After(s.cfg.PollInterval):
		}
		status, respBody, err = s.do(ctx, http.MethodGet, snowflakeStatementsPath+"/"+url.PathEscape(res.StatementHandle), nil, nil)
		if err != nil {
			return nil, nil, false, err
		}
		if res, err = decodeSnowflake(respBody); err != nil {
			return nil, nil, false, err
		}
	}
	if res.ResultSetMetaData == nil || len(res.ResultSetMetaData.RowType) == 0 {
		return nil, nil, false, fmt.Errorf("connection: snowflake: result has no rowType: %w", ErrDecode)
	}
	rowType := res.ResultSetMetaData.RowType
	cols := make([]Column, len(rowType))
	for i, rt := range rowType {
		cols[i] = Column{Name: rt.Name, Type: snowflakeTypeName(rt)}
	}

	// Collect maxRows+1 raw rows at most, fetching further partitions only
	// while they are needed.
	raw := res.Data
	partitions := len(res.ResultSetMetaData.PartitionInfo)
	for p := 1; p < partitions && int64(len(raw)) <= maxRows; p++ {
		if res.StatementHandle == "" {
			return nil, nil, false, fmt.Errorf("connection: snowflake: partitioned result without a handle: %w", ErrDecode)
		}
		_, pBody, err := s.do(ctx, http.MethodGet, snowflakeStatementsPath+"/"+url.PathEscape(res.StatementHandle),
			url.Values{"partition": {strconv.Itoa(p)}}, nil)
		if err != nil {
			return nil, nil, false, err
		}
		part, err := decodeSnowflake(pBody)
		if err != nil {
			return nil, nil, false, err
		}
		raw = append(raw, part.Data...)
	}
	truncated := int64(len(raw)) > maxRows
	if truncated {
		raw = raw[:maxRows]
	}
	rows := make([][]any, 0, len(raw))
	for i, r := range raw {
		row, err := snowflakeRow(r, rowType)
		if err != nil {
			return nil, nil, false, fmt.Errorf("connection: snowflake: row %d: %w", i, err)
		}
		rows = append(rows, row)
	}
	return cols, rows, truncated, nil
}

// do sends one authenticated request and maps a non-2xx status to an
// *Error that carries no body, header or token.
func (s *snowflakeConn) do(ctx context.Context, method, path string, query url.Values, body []byte) (int, []byte, error) {
	token, err := s.cfg.Token(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("connection: snowflake: token unavailable: %w", err)
	}
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return 0, nil, errors.New("connection: snowflake: token is empty or has a control character")
	}
	u := *s.base
	u.Path = strings.TrimSuffix(u.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = query.Encode()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return 0, nil, fmt.Errorf("connection: snowflake: building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Snowflake-Authorization-Token-Type", "KEYPAIR_JWT")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kei-connector-contracts")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		// url.Error quotes the URL, which carries no credential.
		return 0, nil, fmt.Errorf("connection: snowflake: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("connection: snowflake: reading response: %w", err)
	}
	if len(respBody) > MaxResponseBytes {
		return 0, nil, fmt.Errorf("connection: snowflake: response exceeds %d bytes", MaxResponseBytes)
	}
	if err := MapError(Op{ID: snowflakeOpID}, resp.StatusCode, nil); err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, respBody, nil
}

func decodeSnowflake(body []byte) (snowflakeResult, error) {
	var res snowflakeResult
	if err := json.Unmarshal(body, &res); err != nil {
		// The json error can quote provider values; it is not wrapped.
		return res, fmt.Errorf("connection: snowflake: decoding result envelope: %w", ErrDecode)
	}
	return res, nil
}

// snowflakeBindings maps positional arguments to SQL API bindings ("1",
// "2", ...). Values travel as strings.
func snowflakeBindings(args []any) (map[string]snowflakeBinding, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make(map[string]snowflakeBinding, len(args))
	for i, a := range args {
		var b snowflakeBinding
		switch x := a.(type) {
		case nil:
			b = snowflakeBinding{Type: "TEXT"}
		case string:
			b = snowflakeBinding{Type: "TEXT", Value: &x}
		case bool:
			v := strconv.FormatBool(x)
			b = snowflakeBinding{Type: "BOOLEAN", Value: &v}
		case float64:
			var v string
			if x == math.Trunc(x) && math.Abs(x) <= maxExactInt {
				v = strconv.FormatInt(int64(x), 10)
				b = snowflakeBinding{Type: "FIXED", Value: &v}
			} else if math.IsNaN(x) || math.IsInf(x, 0) {
				return nil, fmt.Errorf("connection: snowflake: parameter %d is not a finite number", i+1)
			} else {
				v = strconv.FormatFloat(x, 'g', -1, 64)
				b = snowflakeBinding{Type: "REAL", Value: &v}
			}
		case int64:
			v := strconv.FormatInt(x, 10)
			b = snowflakeBinding{Type: "FIXED", Value: &v}
		case int:
			v := strconv.Itoa(x)
			b = snowflakeBinding{Type: "FIXED", Value: &v}
		default:
			return nil, fmt.Errorf("connection: snowflake: parameter %d has unsupported type %T", i+1, a)
		}
		out[strconv.Itoa(i+1)] = b
	}
	return out, nil
}

// snowflakeTypeName renders the column type the way Snowflake names it in
// DESCRIBE output: NUMBER(p,s), VARCHAR, FLOAT, or the upper-cased type.
func snowflakeTypeName(rt snowflakeRowType) string {
	switch t := strings.ToLower(rt.Type); t {
	case "fixed":
		if rt.Precision != nil && rt.Scale != nil {
			return fmt.Sprintf("NUMBER(%d,%d)", *rt.Precision, *rt.Scale)
		}
		return "NUMBER"
	case "text":
		return "VARCHAR"
	case "real":
		return "FLOAT"
	default:
		return strings.ToUpper(t)
	}
}

// The SQL API's numeric text forms. Every language's Snowflake connection
// uses the same rules (fixtures/connection/snowflake.v1.json).
var (
	snowflakeInteger = regexp.MustCompile(`^-?[0-9]+$`)
	snowflakeDecimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
)

func snowflakeRow(raw json.RawMessage, rowType []snowflakeRowType) ([]any, error) {
	var cells []*string
	if err := json.Unmarshal(raw, &cells); err != nil {
		return nil, fmt.Errorf("cells are not strings or null: %w", ErrDecode)
	}
	if len(cells) != len(rowType) {
		return nil, fmt.Errorf("%d cells for %d columns: %w", len(cells), len(rowType), ErrDecode)
	}
	row := make([]any, len(cells))
	for i, c := range cells {
		if c == nil {
			continue
		}
		v, err := snowflakeCell(*c, rowType[i])
		if err != nil {
			return nil, fmt.Errorf("column %s (%s): %w", rowType[i].Name, rowType[i].Type, err)
		}
		row[i] = v
	}
	return row, nil
}

// snowflakeCell converts one non-null cell. Errors never quote the value.
func snowflakeCell(s string, rt snowflakeRowType) (any, error) {
	switch strings.ToLower(rt.Type) {
	case "fixed":
		if rt.Scale != nil && *rt.Scale > 0 {
			if !snowflakeDecimal.MatchString(s) {
				return nil, fmt.Errorf("not a decimal: %w", ErrDecode)
			}
			return s, nil
		}
		if !snowflakeInteger.MatchString(s) {
			return nil, fmt.Errorf("not an integer: %w", ErrDecode)
		}
		n, _ := new(big.Int).SetString(s, 10)
		if n.IsInt64() {
			return n.Int64(), nil // ToValue keeps values beyond ±2^53 as strings
		}
		return s, nil
	case "real":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("not a float: %w", ErrDecode)
		}
		return f, nil
	case "boolean":
		b, err := strconv.ParseBool(s)
		if err != nil {
			return nil, fmt.Errorf("not a boolean: %w", ErrDecode)
		}
		return b, nil
	case "date":
		days, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("date is not days since the epoch: %w", ErrDecode)
		}
		return time.Unix(days*86400, 0).UTC(), nil
	case "timestamp_ntz", "timestamp_ltz", "timestamp_tz":
		// "<seconds>.<fraction>" since the epoch in UTC; TIMESTAMP_TZ appends
		// " <offset>", the display offset in minutes plus 1440.
		epoch, _, _ := strings.Cut(s, " ")
		t, err := parseEpoch(epoch)
		if err != nil {
			return nil, err
		}
		return t, nil
	default:
		return s, nil
	}
}

func parseEpoch(s string) (time.Time, error) {
	secStr, frac, hasFrac := strings.Cut(s, ".")
	sec, err := strconv.ParseInt(secStr, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("timestamp is not seconds since the epoch: %w", ErrDecode)
	}
	var nsec int64
	if hasFrac {
		if frac == "" || len(frac) > 9 {
			return time.Time{}, fmt.Errorf("timestamp fraction: %w", ErrDecode)
		}
		frac += strings.Repeat("0", 9-len(frac))
		if nsec, err = strconv.ParseInt(frac, 10, 64); err != nil {
			return time.Time{}, fmt.Errorf("timestamp fraction: %w", ErrDecode)
		}
		if sec < 0 || strings.HasPrefix(secStr, "-") {
			nsec = -nsec
		}
	}
	return time.Unix(sec, nsec).UTC(), nil
}
