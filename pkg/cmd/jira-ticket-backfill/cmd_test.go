package jiraticketbackfill

import (
	"errors"
	"strings"
	"testing"
)

func TestPrintPlannedUpdates(t *testing.T) {
	var output strings.Builder
	updates := []PlannedUpdate{
		{TicketRow: TicketRow{IssueID: "123", IssueKey: "EXAMPLE-1"}, Count: 42},
		{TicketRow: TicketRow{IssueID: "456", IssueKey: "EXAMPLE-2"}, Count: 0},
	}

	if err := printPlannedUpdates(&output, updates); err != nil {
		t.Fatal(err)
	}

	expected := "PLANNED customer_case_count=42 issue_id=123 issue_key=EXAMPLE-1\n" +
		"PLANNED customer_case_count=0 issue_id=456 issue_key=EXAMPLE-2\n"
	if output.String() != expected {
		t.Fatalf("unexpected planned updates output:\n got: %q\nwant: %q", output.String(), expected)
	}
}

func TestPrintPlannedUpdatesReturnsWriteError(t *testing.T) {
	writeErr := errors.New("write failed")

	err := printPlannedUpdates(errorWriter{err: writeErr}, []PlannedUpdate{{TicketRow: TicketRow{IssueID: "123", IssueKey: "EXAMPLE-1"}}})
	if !errors.Is(err, writeErr) {
		t.Fatalf("expected write error, got: %v", err)
	}
}

type errorWriter struct {
	err error
}

func (w errorWriter) Write([]byte) (int, error) {
	return 0, w.err
}
