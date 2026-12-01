package daemon

import (
	"reflect"
	"strings"
	"testing"

	"nontica/internal/protocol"
)

func TestParseFollowupSuggestions(t *testing.T) {
	two := []protocol.FollowupSuggestion{
		{Label: "深入细节", Prompt: "这段逻辑的边界条件是什么？"},
		{Label: "换个角度", Prompt: "如果换成异步实现会怎样？"},
	}
	cases := []struct {
		name string
		in   string
		want []protocol.FollowupSuggestion
		ok   bool
	}{
		{name: "plain object", in: `{"suggestions":[{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"},{"label":"换个角度","prompt":"如果换成异步实现会怎样？"}]}`, want: two, ok: true},
		{name: "json fence", in: "```json\n" + `{"suggestions":[{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"},{"label":"换个角度","prompt":"如果换成异步实现会怎样？"}]}` + "\n```", want: two, ok: true},
		{name: "bare fence", in: "```\n" + `{"suggestions":[{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"}]}` + "\n```", want: two[:1], ok: true},
		{name: "prose before and after", in: "好的，以下是建议：\n" + `{"suggestions":[{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"}]}` + "\n希望有帮助！", want: two[:1], ok: true},
		{name: "bare array", in: `[{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"}]`, want: two[:1], ok: true},
		{name: "empty envelope", in: `{"suggestions":[]}`, want: []protocol.FollowupSuggestion{}, ok: true},
		{name: "empty array", in: `[]`, want: []protocol.FollowupSuggestion{}, ok: true},
		{name: "invalid json", in: `{"suggestions":[{"label":"a","prompt":"b"}`, ok: false},
		{name: "truncated json", in: `{"suggestions":[{"label":"深入细节","prompt":"这段逻辑的边界条`, ok: false},
		// Prose may contain brackets before the real JSON: the balanced scan
		// must skip the stray opener and still find the object.
		{name: "brackets in prose before json", in: "[draft] here is the JSON (see [1]):\n" + `{"suggestions":[{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"}]}`, want: two[:1], ok: true},
		{name: "json inside prose with trailing brackets", in: "建议如下：" + `{"suggestions":[{"label":"换个角度","prompt":"如果换成异步实现会怎样？"}]}` + "（仅供参考 [not json]）", want: two[1:], ok: true},
		{name: "null suggestions", in: `{"suggestions":null}`, ok: false},
		{name: "non-array suggestions", in: `{"suggestions":{"label":"a","prompt":"b"}}`, ok: false},
		{name: "object without suggestions", in: `{"label":"a","prompt":"b"}`, ok: false},
		{name: "plain text", in: "I cannot suggest anything.", ok: false},
		{name: "empty output", in: "   ", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseFollowupSuggestions(tc.in)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %+v)", ok, tc.ok, got)
			}
			if !tc.ok {
				return
			}
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNormalizeFollowupSuggestions(t *testing.T) {
	t.Run("trims fields", func(t *testing.T) {
		got := normalizeFollowupSuggestions([]protocol.FollowupSuggestion{{Label: "  深入细节 \n", Prompt: "\t这段逻辑的边界条件是什么？ "}})
		want := []protocol.FollowupSuggestion{{Label: "深入细节", Prompt: "这段逻辑的边界条件是什么？"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("drops invalid items", func(t *testing.T) {
		longLabel := strings.Repeat("长", followupLabelMaxRunes+1)
		longPrompt := strings.Repeat("问", followupPromptMaxRunes+1)
		maxLabel := strings.Repeat("长", followupLabelMaxRunes)
		maxPrompt := strings.Repeat("问", followupPromptMaxRunes)
		in := []protocol.FollowupSuggestion{
			{Label: "", Prompt: "empty label"},
			{Label: "empty prompt", Prompt: "   "},
			{Label: longLabel, Prompt: "over the label limit"},
			{Label: "over the prompt limit", Prompt: longPrompt},
			{Label: maxLabel, Prompt: maxPrompt}, // exactly at both limits: kept
		}
		got := normalizeFollowupSuggestions(in)
		if len(got) != 1 || got[0].Label != maxLabel || got[0].Prompt != maxPrompt {
			t.Fatalf("only the at-limit item must survive; got %d items", len(got))
		}
	})

	t.Run("drops exact and near duplicates keeping the first", func(t *testing.T) {
		in := []protocol.FollowupSuggestion{
			{Label: "Reset password", Prompt: "How do I reset the password?"},
			{Label: "Reset password", Prompt: "How do I reset the password?"},                     // exact copy
			{Label: "reset  password!", Prompt: "how do i reset the password"},                    // case / punctuation
			{Label: "Password reset steps", Prompt: "How do I reset the password now?"},           // prompt bigrams 0.90 → same question
			{Label: "Change password", Prompt: "How do I change the password?"},                   // 0.63 → distinct
			{Label: "Deploy", Prompt: "What is the rollback procedure for the last release?"},     // unrelated
			{Label: "Rollback", Prompt: "What is the rollback procedure for the latest release?"}, // 0.97 → near-duplicate of Deploy
		}
		got := normalizeFollowupSuggestions(in)
		labels := make([]string, 0, len(got))
		for _, s := range got {
			labels = append(labels, s.Label)
		}
		want := []string{"Reset password", "Change password", "Deploy"}
		if !reflect.DeepEqual(labels, want) {
			t.Fatalf("labels = %v, want %v", labels, want)
		}
	})

	t.Run("caps at three in order", func(t *testing.T) {
		in := []protocol.FollowupSuggestion{
			{Label: "one", Prompt: "What is the first step?"},
			{Label: "two", Prompt: "Which library should I pick?"},
			{Label: "three", Prompt: "How much will this cost?"},
			{Label: "four", Prompt: "Who maintains the project?"},
		}
		got := normalizeFollowupSuggestions(in)
		if len(got) != followupMaxSuggestions || got[0].Label != "one" || got[1].Label != "two" || got[2].Label != "three" {
			t.Fatalf("got %+v, want the first three items", got)
		}
	})

	t.Run("all invalid yields non-nil empty", func(t *testing.T) {
		got := normalizeFollowupSuggestions([]protocol.FollowupSuggestion{{Label: "", Prompt: ""}})
		if got == nil || len(got) != 0 {
			t.Fatalf("got %#v, want a non-nil empty slice", got)
		}
		got = normalizeFollowupSuggestions(nil)
		if got == nil || len(got) != 0 {
			t.Fatalf("nil input: got %#v, want a non-nil empty slice", got)
		}
	})

	t.Run("chinese near duplicate", func(t *testing.T) {
		in := []protocol.FollowupSuggestion{
			{Label: "深入细节", Prompt: "这段逻辑的边界条件是什么？"},
			{Label: "深入细节", Prompt: "这段逻辑的边界条件是什么"}, // punctuation only
			{Label: "落地实操", Prompt: "我该怎么在本地跑起来？"},
		}
		got := normalizeFollowupSuggestions(in)
		if len(got) != 2 || got[0].Prompt != "这段逻辑的边界条件是什么？" || got[1].Label != "落地实操" {
			t.Fatalf("got %+v, want the first and third items", got)
		}
	})
}

func TestFollowupNearDuplicateCJK(t *testing.T) {
	// Bigrams make CJK text comparable without spaces: identical after
	// normalization collides, distinct phrasing does not.
	if !followupNearDuplicate("深入细节", "边界条件是什么？", []protocol.FollowupSuggestion{{Label: "深入细节", Prompt: "别的"}}) {
		t.Fatal("equal normalized labels must collide")
	}
	if followupNearDuplicate("深入细节", "边界条件是什么？", []protocol.FollowupSuggestion{{Label: "换个角度", Prompt: "如果换成异步实现会怎样？"}}) {
		t.Fatal("distinct CJK fields must not collide")
	}
}
