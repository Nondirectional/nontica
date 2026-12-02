package service

import "testing"

// TestCanTransitionIssue_InProgressToOpen pins the 12-02-idle-auto-run state
// machine addition: a human may re-queue an in_progress issue (the auto-run
// scheduler only picks up open issues), while every other in_progress target
// stays rejected.
func TestCanTransitionIssue_InProgressToOpen(t *testing.T) {
	if !CanTransitionIssue(IssueStatusInProgress, IssueStatusOpen) {
		t.Fatal("in_progress → open must be an allowed human transition")
	}
	for _, to := range []string{IssueStatusInProgress, IssueStatusInReview, IssueStatusDone} {
		if CanTransitionIssue(IssueStatusInProgress, to) {
			t.Fatalf("in_progress → %s must be rejected", to)
		}
	}
	// The other whitelist entries are unchanged.
	if !CanTransitionIssue(IssueStatusInReview, IssueStatusDone) ||
		!CanTransitionIssue(IssueStatusInReview, IssueStatusOpen) ||
		!CanTransitionIssue(IssueStatusDone, IssueStatusOpen) {
		t.Fatal("pre-existing human transitions must stay allowed")
	}
	for _, from := range []string{IssueStatusOpen, "", "unknown"} {
		for _, to := range []string{IssueStatusOpen, IssueStatusInProgress, IssueStatusInReview, IssueStatusDone} {
			if CanTransitionIssue(from, to) {
				t.Fatalf("%q → %q must be rejected", from, to)
			}
		}
	}
}
