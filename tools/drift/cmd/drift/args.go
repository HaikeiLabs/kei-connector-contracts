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
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// placeholder matches ${NAME} inside a request-file string value.
var placeholder = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`)

// expandArgs replaces ${KEI_SANDBOX_<CONNECTOR>_<FIELD>} placeholders in
// every string of a request's args with the environment value. The request
// files are public, so sandbox resource names (owner, repo, team, issue
// numbers) live in the environment, not in the repo.
//
// A placeholder that is not KEI_SANDBOX_*, names a secret credential field
// (a token must never reach a URL or body), or is unset is an error naming
// the variable, never its value.
func expandArgs(args json.RawMessage, env map[string]string, secrets map[string]bool) (json.RawMessage, error) {
	if len(args) == 0 {
		return args, nil
	}
	var v any
	if err := json.Unmarshal(args, &v); err != nil {
		return nil, fmt.Errorf("request args: %v", err)
	}
	var firstErr error
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			return placeholder.ReplaceAllStringFunc(t, func(m string) string {
				name := m[2 : len(m)-1]
				var err error
				switch val := env[name]; {
				case !strings.HasPrefix(name, envPrefix):
					err = fmt.Errorf("request args: placeholder %s is not a %s* variable", name, envPrefix)
				case secrets[name]:
					err = fmt.Errorf("request args: placeholder %s names a credential", name)
				case val == "":
					err = fmt.Errorf("missing sandbox resource env %s", name)
				default:
					return val
				}
				if firstErr == nil {
					firstErr = err
				}
				return m
			})
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		case map[string]any:
			for k := range t {
				t[k] = walk(t[k])
			}
		}
		return x
	}
	v = walk(v)
	if firstErr != nil {
		return nil, firstErr
	}
	return json.Marshal(v)
}

// parseRequire returns the connector ids that must run, from the -require
// flag or, when the flag is empty, KEI_DRIFT_REQUIRE. Both are
// comma-separated.
func parseRequire(flagVal, envVal string) []string {
	src := flagVal
	if src == "" {
		src = envVal
	}
	var out []string
	for _, id := range strings.Split(src, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}
