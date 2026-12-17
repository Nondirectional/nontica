package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newUpdateFlagSetForTest(t *testing.T, args ...string) (*pflag.FlagSet, agentUpdateFlags) {
	t.Helper()
	var flags agentUpdateFlags
	fs := pflag.NewFlagSet("update", pflag.ContinueOnError)
	fs.StringVar(&flags.name, "name", "", "")
	fs.StringVar(&flags.model, "model", "", "")
	fs.StringVar(&flags.thinking, "thinking", "", "")
	fs.StringVar(&flags.runtimeID, "runtime", "", "")
	fs.Int32Var(&flags.maxConcurrent, "max-concurrent", 0, "")
	fs.StringVar(&flags.instruction, "instruction", "", "")
	fs.StringVar(&flags.instructionFile, "instruction-file", "", "")
	fs.StringArrayVar(&flags.skills, "skill", nil, "")
	fs.BoolVar(&flags.followupSuggestions, "followup-suggestions", false, "")
	fs.BoolVar(&flags.followupSuggestionsDisabled, "followup-suggestions-disabled", false, "")
	fs.StringVar(&flags.project, "project", "", "")
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	return fs, flags
}

func TestBuildAgentUpdateBodySkillsAndFollowup(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t,
		"--skill", " /skills/a ", "--skill", "", "--skill", "/skills/b",
		"--followup-suggestions",
	)
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if got := body["skills"]; !reflect.DeepEqual(got, []string{"/skills/a", "/skills/b"}) {
		t.Errorf("skills = %#v", got)
	}
	want := map[string]any{
		"skills":               []string{"/skills/a", "/skills/b"},
		"followup_suggestions": true,
	}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %#v, want %#v", body, want)
	}
}

func TestBuildAgentUpdateBodyFollowupSuggestions(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--followup-suggestions")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["followup_suggestions"] != true {
		t.Fatalf("followup_suggestions = %v, want true", body["followup_suggestions"])
	}
	fs, flags = newUpdateFlagSetForTest(t, "--followup-suggestions-disabled")
	body, err = buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["followup_suggestions"] != false {
		t.Fatalf("followup_suggestions = %v, want false", body["followup_suggestions"])
	}
	fs, flags = newUpdateFlagSetForTest(t, "--followup-suggestions", "--followup-suggestions-disabled")
	if _, err := buildAgentUpdateBody(fs, flags); err == nil {
		t.Fatal("want an error when both followup flags are set")
	}
}

func TestAgentCommandsOmitRemovedMCPAndExtensionFlags(t *testing.T) {
	removed := []string{
		"mcp",
		"mcp-enabled",
		"mcp-disabled",
		"mcp-inherit-pi",
		"mcp-inherit-pi-disabled",
		"extensions-inherit-pi",
		"extensions-inherit-pi-disabled",
	}
	for _, newCmd := range []func() *cobra.Command{newAgentCreateCmd, newAgentUpdateCmd} {
		cmd := newCmd()
		for _, name := range removed {
			if cmd.Flags().Lookup(name) != nil {
				t.Errorf("%s still exposes --%s", cmd.Name(), name)
			}
		}
		var help bytes.Buffer
		cmd.SetOut(&help)
		cmd.SetArgs(nil)
		if err := cmd.Help(); err != nil {
			t.Fatalf("%s help: %v", cmd.Name(), err)
		}
		for _, name := range removed {
			if strings.Contains(help.String(), "--"+name) {
				t.Errorf("%s help still mentions --%s", cmd.Name(), name)
			}
		}
		if cmd.Flags().Lookup("skill") == nil || cmd.Flags().Lookup("followup-suggestions") == nil {
			t.Errorf("%s must keep --skill and --followup-suggestions", cmd.Name())
		}
	}
}

func TestFollowupMark(t *testing.T) {
	tests := []struct {
		name  string
		agent agentView
		want  string
	}{
		{name: "off", agent: agentView{}, want: "-"},
		{name: "on", agent: agentView{FollowupSuggestions: true}, want: "on"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := followupMark(tt.agent); got != tt.want {
				t.Fatalf("followupMark = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildAgentUpdateBodyOnlyChangedFlags(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--model", "gpt-x", "--thinking", "high")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	want := map[string]any{"model": "gpt-x", "thinking_level": "high"}
	if len(body) != len(want) {
		t.Fatalf("body = %v, want %v", body, want)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
}

func TestBuildAgentUpdateBodyExplicitEmptyInstruction(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--instruction", "")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if len(body) != 1 || body["instruction"] != "" {
		t.Fatalf("body = %v, want {instruction: \"\"}", body)
	}
}

func TestBuildAgentUpdateBodyInstructionFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "instr.md")
	content := "Always answer in Chinese.\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, flags := newUpdateFlagSetForTest(t, "--instruction-file", path)
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["instruction"] != content {
		t.Fatalf("body[instruction] = %q, want %q", body["instruction"], content)
	}
}

func TestBuildAgentUpdateBodyMaxConcurrent(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--max-concurrent", "3")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["max_concurrent_tasks"] != int32(3) {
		t.Fatalf("body = %v, want max_concurrent_tasks=3", body)
	}
}

func TestBuildAgentUpdateBodyMutuallyExclusiveInstructionFlags(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--instruction", "a", "--instruction-file", "/tmp/x.md")
	if _, err := buildAgentUpdateBody(fs, flags); err == nil || !strings.Contains(err.Error(), "不能同时使用") {
		t.Fatalf("err = %v, want mutual-exclusion error", err)
	}
}

func TestBuildAgentUpdateBodyNoFieldsChanged(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t)
	if _, err := buildAgentUpdateBody(fs, flags); !errors.Is(err, errNoAgentUpdateFields) {
		t.Fatalf("err = %v, want errNoAgentUpdateFields", err)
	}
}

// --project 的三态（12-08）：显式 "" 是真实的解绑值（键进 body）；不传
// flag 不改所属项目（键不进 body）；只传 --project 也算指定了字段，不会
// 误报 errNoAgentUpdateFields。解析为项目 id 由 RunE 做，不在纯函数里。
func TestBuildAgentUpdateBodyProjectExplicitEmpty(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--project", "")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if len(body) != 1 || body["project_id"] != "" {
		t.Fatalf("body = %v, want {project_id: \"\"}", body)
	}
}

func TestBuildAgentUpdateBodyProjectUnchanged(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--model", "m")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if _, has := body["project_id"]; has {
		t.Fatalf("body must omit project_id without --project, got %v", body)
	}
}

func TestBuildAgentUpdateBodyProjectOnlyIsAField(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--project", "x")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["project_id"] != "x" {
		t.Fatalf("body = %v, want project_id kept as the raw ref for RunE to resolve", body)
	}
}

func TestResolveAgentInstructionFileReadFailure(t *testing.T) {
	if _, err := resolveAgentInstruction("", filepath.Join(t.TempDir(), "missing.md")); err == nil {
		t.Fatal("expected read failure error")
	}
}

func TestInstructionMark(t *testing.T) {
	yes := "yes"
	empty := ""
	if got := instructionMark(&yes); got != "yes" {
		t.Fatalf("instructionMark(yes) = %q", got)
	}
	if got := instructionMark(&empty); got != "-" {
		t.Fatalf("instructionMark(empty) = %q", got)
	}
	if got := instructionMark(nil); got != "-" {
		t.Fatalf("instructionMark(nil) = %q", got)
	}
}
