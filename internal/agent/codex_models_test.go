package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func writeFakeCodexForModels(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake codex is unix only")
	}
	path := filepath.Join(t.TempDir(), "fake-codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func codexModelHandshakeScript() []string {
	return []string{
		`read init`,
		`id=$(printf '%s' "$init" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')`,
		`printf '{"id":"%s","result":{"codexHome":"/tmp/fake","platformFamily":"unix","platformOs":"linux","userAgent":"fake"}}\n' "$id"`,
		`read initialized`,
	}
}

func codexAccountReadScript(result string) string {
	return "read account; " + codexReadIDScript("account") +
		`printf '{"id":"%s","result":` + result + `}\n' "$id"`
}

func codexModelPageScript(result string) string {
	return "read page; " + codexReadIDScript("page") +
		`printf '{"id":"%s","result":` + result + `}\n' "$id"`
}

func codexReadIDScript(name string) string {
	return `id=$(printf '%s' "$` + name + `" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p'); `
}

func TestListCodexModelsPaginatesAndMapsFields(t *testing.T) {
	script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
		codexAccountReadScript(`{"requiresOpenaiAuth":true,"account":{"type":"apiKey"}}`),
		codexModelPageScript(`{"data":[{"id":"bare-5","model":"gpt-5","displayName":"GPT-5","inputModalities":["image","text"],"isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"none","description":"none"},{"reasoningEffort":"high","description":"high"},{"reasoningEffort":"high","description":"duplicate"},{"reasoningEffort":"ultra","description":"unsupported"}]}],"nextCursor":"p2"}`),
		codexModelPageScript(`{"data":[{"id":"bare-4","model":"gpt-4.1","displayName":"GPT-4.1","inputModalities":["text"]}]}`),
	}...), "\n"))

	models, err := ListCodexModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListCodexModels: %v", err)
	}
	levels := []string{"off", "high"}
	want := []CodexModel{
		{ID: "bare-5", Name: "GPT-5", Input: []string{"image", "text"}, Reasoning: true, Default: true, ThinkingLevels: &levels},
		{ID: "bare-4", Name: "GPT-4.1", Input: []string{"text"}},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

func TestListCodexModelsDistinguishesEmptyAndLegacyThinkingLevels(t *testing.T) {
	script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
		codexAccountReadScript(`{"requiresOpenaiAuth":false}`),
		codexModelPageScript(`{"data":[{"id":"empty","model":"empty","displayName":"Empty","supportedReasoningEfforts":[]},{"id":"legacy","model":"legacy","displayName":"Legacy"}]}`),
	}...), "\n"))

	models, err := ListCodexModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListCodexModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2", len(models))
	}
	if models[0].ThinkingLevels == nil || len(*models[0].ThinkingLevels) != 0 {
		t.Fatalf("explicit empty efforts = %#v, want non-nil empty slice", models[0].ThinkingLevels)
	}
	if models[1].ThinkingLevels != nil {
		t.Fatalf("legacy missing efforts = %#v, want nil", models[1].ThinkingLevels)
	}
}

func TestListCodexModelsAcceptsEmptyCatalog(t *testing.T) {
	script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
		codexAccountReadScript(`{"requiresOpenaiAuth":false}`),
		codexModelPageScript(`{"data":[]}`),
	}...), "\n"))

	models, err := ListCodexModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListCodexModels: %v", err)
	}
	if models == nil || len(models) != 0 {
		t.Fatalf("empty catalog = %+v, want an empty non-nil slice", models)
	}
}

func TestListCodexModelsRequiresAuthFlag(t *testing.T) {
	script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
		codexAccountReadScript(`{"account":{"type":"apiKey"}}`),
	}...), "\n"))

	_, err := ListCodexModels(context.Background(), script)
	if !errors.Is(err, errCodexAccountFieldMissing) {
		t.Fatalf("error = %v, want missing requiresOpenaiAuth error", err)
	}
}

func TestListCodexModelsReportsLoginSeparately(t *testing.T) {
	tests := []struct {
		name        string
		account     string
		rpcError    string
		wantMessage string
	}{
		{name: "no account", account: `{"requiresOpenaiAuth":true}`},
		{name: "rpc login error", rpcError: "login required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			accountScript := codexAccountReadScript(tc.account)
			if tc.rpcError != "" {
				accountScript = "read account; " + codexReadIDScript("account") +
					`printf '{"id":"%s","error":{"code":-32001,"message":"` + tc.rpcError + `"}}\n' "$id"`
			}
			script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{accountScript}...), "\n"))
			_, err := ListCodexModels(context.Background(), script)
			if !errors.Is(err, ErrCodexLoginRequired) {
				t.Fatalf("error = %v, want ErrCodexLoginRequired", err)
			}
		})
	}
}

func TestListCodexModelsDoesNotMisclassifyAccountRPCErrors(t *testing.T) {
	secret := "sk-supersecret-value"
	script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
		"read account; " + codexReadIDScript("account") +
			`printf '{"id":"%s","error":{"code":-32001,"message":"quota ` + secret + `"}}\n' "$id"`,
	}...), "\n"))

	_, err := ListCodexModels(context.Background(), script)
	if errors.Is(err, ErrCodexLoginRequired) {
		t.Fatalf("quota error must not become a login error: %v", err)
	}
	if !errors.Is(err, errCodexAccountUnavailable) {
		t.Fatalf("error = %v, want account unavailable", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked the provider message: %v", err)
	}
}

func TestListCodexModelsDistinguishesMissingFields(t *testing.T) {
	tests := []struct {
		name   string
		result string
		want   error
	}{
		{name: "missing data", result: `{}`, want: nil},
		{name: "null data", result: `{"data":null}`, want: nil},
		{name: "model without id", result: `{"data":[{"model":"gpt-5","displayName":"GPT-5"}]}`, want: errCodexModelIDMissing},
		{name: "model without name", result: `{"data":[{"id":"bare-5"}]}`, want: errCodexModelNameMissing},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
				codexAccountReadScript(`{"requiresOpenaiAuth":false}`),
				codexModelPageScript(tc.result),
			}...), "\n"))

			_, err := ListCodexModels(context.Background(), script)
			if err == nil {
				t.Fatalf("%s must fail", tc.name)
			}
			if errors.Is(err, ErrCodexLoginRequired) {
				t.Fatalf("%s must not be reported as a login error: %v", tc.name, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestListCodexModelsRejectsRepeatedCursor(t *testing.T) {
	script := writeFakeCodexForModels(t, strings.Join(append(codexModelHandshakeScript(), []string{
		codexAccountReadScript(`{"requiresOpenaiAuth":false}`),
		codexModelPageScript(`{"data":[{"id":"a","model":"a","displayName":"A"}],"nextCursor":"same"}`),
		codexModelPageScript(`{"data":[{"id":"b","model":"b","displayName":"B"}],"nextCursor":"same"}`),
	}...), "\n"))

	_, err := ListCodexModels(context.Background(), script)
	if err == nil || !strings.Contains(err.Error(), "repeated a pagination cursor") {
		t.Fatalf("error = %v, want repeated cursor", err)
	}
}

func TestListCodexModelsUsesNeutralCwd(t *testing.T) {
	cwdFile := filepath.Join(t.TempDir(), "cwd")
	t.Setenv("CODEX_CWD_FILE", cwdFile)
	script := writeFakeCodexForModels(t, strings.Join(append([]string{
		`printf '%s\n' "$PWD" > "$CODEX_CWD_FILE"`,
	}, append(codexModelHandshakeScript(), []string{
		codexAccountReadScript(`{"requiresOpenaiAuth":false}`),
		codexModelPageScript(`{"data":[]}`),
	}...)...), "\n"))

	if _, err := ListCodexModels(context.Background(), script); err != nil {
		t.Fatalf("ListCodexModels: %v", err)
	}
	cwd, err := os.ReadFile(cwdFile)
	if err != nil {
		t.Fatal(err)
	}
	recorded := strings.TrimSpace(string(cwd))
	info, err := os.Stat(recorded)
	if err != nil || !info.IsDir() {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("probe cwd %q is not a directory: %v", recorded, err)
	}
	if !strings.HasPrefix(recorded, os.TempDir()+string(os.PathSeparator)) {
		t.Fatalf("probe cwd = %q, want a neutral temp directory", recorded)
	}
}
