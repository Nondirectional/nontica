package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// CodexSkill identifies one native skill selected from a machine's catalog.
// The path is only an identifier. Every run re-discovers it through the same
// app-server process before turn/start.
type CodexSkill struct {
	Name string
	Path string
}

const (
	codexSkillProbeTimeout = 20 * time.Second
	codexSkillSource       = "skill"
	codexSkillOrigin       = "codex"
	codexSkillFileName     = "SKILL.md"
)

var errCodexSkillInvalid = errors.New("invalid codex skill")

// codexSkillInvalidError marks a rejected or unavailable skill as a local
// input failure. Its text deliberately omits caller-controlled names and
// paths so a directory such as "network" cannot reclassify it as a provider
// transport retry by generic error-text heuristics.
type codexSkillInvalidError struct {
	text string
}

func (e codexSkillInvalidError) Error() string { return e.text }

func (codexSkillInvalidError) Is(target error) bool {
	return target == errCodexSkillInvalid
}

func invalidCodexSkill(text string) error {
	return codexSkillInvalidError{text: text}
}

type codexSkillsListParams struct {
	Cwds        []string `json:"cwds"`
	ForceReload bool     `json:"forceReload"`
}

type codexSkillsListEntry struct {
	Cwd    string          `json:"cwd"`
	Skills json.RawMessage `json:"skills"`
}

type codexSkillMetadata struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Scope       string `json:"scope"`
	Enabled     *bool  `json:"enabled"`
}

// ListCodexSkills probes the installed app-server in opts.Cwd and returns its
// enabled native skills as a command catalog. The probe uses one isolated,
// short-lived process group and always closes it before returning.
func ListCodexSkills(ctx context.Context, executable string, opts ExecOptions) ([]CommandInfo, error) {
	cwd, err := codexCwd(opts.Cwd)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, codexSkillProbeTimeout)
	defer cancel()

	rpc, err := startCodexRPC(probeCtx, executable, cwd)
	if err != nil {
		return nil, fmt.Errorf("start codex skill probe: %w", err)
	}
	skills, listErr := requestCodexSkills(probeCtx, rpc, cwd)
	closeErr := rpc.Close()
	if listErr != nil && closeErr != nil {
		return nil, errors.Join(listErr, fmt.Errorf("close codex skill probe: %w", closeErr))
	}
	if listErr != nil {
		return nil, listErr
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close codex skill probe: %w", closeErr)
	}
	return codexSkillCommands(skills), nil
}

// requestCodexSkills calls skills/list on an existing app-server connection.
// It never starts a second process: turns use the same connection and cwd.
func requestCodexSkills(ctx context.Context, rpc *codexRPC, cwd string) ([]codexSkillMetadata, error) {
	cwd, err := codexCwd(cwd)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	params := codexSkillsListParams{Cwds: []string{cwd}, ForceReload: true}
	if err = rpc.Call(ctx, "skills/list", params, &raw); err != nil {
		return nil, fmt.Errorf("codex skills/list: %w", err)
	}
	skills, err := decodeCodexSkills(raw, cwd)
	if err != nil {
		return nil, invalidCodexSkill(err.Error())
	}
	return skills, nil
}

func decodeCodexSkills(raw json.RawMessage, cwd string) ([]codexSkillMetadata, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("codex skills/list response is not an object")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, errors.New("codex skills/list response is malformed")
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 || data[0] != '[' {
		return nil, errors.New("codex skills/list response has no data array")
	}
	var entries []codexSkillsListEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, errors.New("codex skills/list data is malformed")
	}

	wantCwd := filepath.Clean(cwd)
	var matched []codexSkillMetadata
	entriesForCwd := 0
	for _, entry := range entries {
		entryCwd := strings.TrimSpace(entry.Cwd)
		if entryCwd == "" || !filepath.IsAbs(entryCwd) || filepath.Clean(entryCwd) != wantCwd {
			continue
		}
		entriesForCwd++
		rawSkills := bytes.TrimSpace(entry.Skills)
		if len(rawSkills) == 0 || rawSkills[0] != '[' {
			return nil, errors.New("codex skills/list entry has no skills array")
		}
		var skills []codexSkillMetadata
		if err := json.Unmarshal(rawSkills, &skills); err != nil {
			return nil, errors.New("codex skills/list skills are malformed")
		}
		matched = append(matched, skills...)
	}
	if entriesForCwd == 0 {
		return nil, errors.New("codex skills/list response has no entry for the requested directory")
	}
	if entriesForCwd > 1 {
		return nil, errors.New("codex skills/list response has multiple entries for the requested directory")
	}
	if matched == nil {
		return []codexSkillMetadata{}, nil
	}
	return matched, nil
}

func codexSkillCommands(skills []codexSkillMetadata) []CommandInfo {
	commands := make([]CommandInfo, 0, len(skills))
	for _, skill := range skills {
		if skill.Enabled == nil || !*skill.Enabled {
			continue
		}
		if err := validateCodexSkillIdentity(skill.Name, skill.Path); err != nil {
			continue
		}
		commands = append(commands, CommandInfo{
			Name:        skill.Name,
			Description: skill.Description,
			Source:      codexSkillSource,
			Path:        skill.Path,
			Scope:       skill.Scope,
			Origin:      codexSkillOrigin,
		})
	}
	return commands
}

func validateCodexSkill(skill *CodexSkill) error {
	if skill == nil {
		return nil
	}
	return validateCodexSkillIdentity(skill.Name, skill.Path)
}

func validateCodexSkillIdentity(name, path string) error {
	if name == "" || strings.TrimSpace(name) != name || codexSkillHasControl(name) ||
		strings.ContainsAny(name, `/\$`) {
		return invalidCodexSkill("invalid codex skill name")
	}
	if path == "" || codexSkillHasControl(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Base(path) != codexSkillFileName {
		return invalidCodexSkill("invalid codex skill path")
	}
	return nil
}

func codexSkillHasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// verifyCodexSkill re-discovers the selected skill at the turn's own cwd on
// the already-running app-server. Any missing, disabled, mismatched or
// malformed entry blocks turn/start instead of falling back to plain text.
func verifyCodexSkill(ctx context.Context, rpc *codexRPC, cwd string, selected *CodexSkill) error {
	if err := validateCodexSkill(selected); err != nil {
		return err
	}
	if selected == nil {
		return nil
	}
	skills, err := requestCodexSkills(ctx, rpc, cwd)
	if err != nil {
		return err
	}
	disabled := false
	for _, skill := range skills {
		if skill.Name != selected.Name || skill.Path != selected.Path {
			continue
		}
		if skill.Enabled == nil || !*skill.Enabled {
			disabled = true
			continue
		}
		return nil
	}
	if disabled {
		return invalidCodexSkill("codex skill is disabled")
	}
	return invalidCodexSkill("codex skill is unavailable for this directory")
}
