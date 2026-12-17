package jiraticketbackfill

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"

	jiraBaseClient "github.com/andygrunwald/go-jira"
	"github.com/openshift/ci-search/jira"
)

func TestBuildTicketQuery(t *testing.T) {
	query, err := buildTicketQuery("ci-search-project", "jira_data", "tickets_dedup", 0)
	if err != nil {
		t.Fatal(err)
	}
	expected := "SELECT * FROM `ci-search-project.jira_data.tickets_dedup` WHERE customer_case_count IS NULL ORDER BY issue.key"
	if query != expected {
		t.Fatalf("unexpected query:\n got: %s\nwant: %s", query, expected)
	}

	query, err = buildTicketQuery("ci-search-project", "jira_data", "tickets_dedup", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(query, " LIMIT 10") {
		t.Fatalf("expected query to include a limit, got %s", query)
	}

	invalidIdentifiers := []string{"bad-project`", "bad-dataset\"", "bad-table;"}
	for _, invalid := range invalidIdentifiers {
		for position := range []string{"project", "dataset", "view"} {
			identifiers := []string{"valid-project", "valid-dataset", "valid-table"}
			identifiers[position] = invalid
			if _, err := buildTicketQuery(identifiers[0], identifiers[1], identifiers[2], 0); err == nil {
				t.Fatalf("expected identifier %q in position %d to be rejected", invalid, position)
			}
		}
	}
}

func TestBatchIssueKeys(t *testing.T) {
	rows := []TicketRow{
		{IssueKey: "EXAMPLE-1"},
		{IssueKey: "EXAMPLE-2"},
		{IssueKey: "EXAMPLE-3"},
		{IssueKey: "A-1"},
	}

	batches, err := batchIssueKeys(rows, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(batches, [][]string{{"EXAMPLE-1", "EXAMPLE-2"}, {"EXAMPLE-3", "A-1"}}) {
		t.Fatalf("unexpected batches: %v", batches)
	}

	for _, row := range []TicketRow{{IssueKey: ""}, {IssueKey: "invalid"}, {IssueKey: "EXAMPLE"}, {IssueKey: "EXAMPLE-1\""}} {
		if _, err := batchIssueKeys([]TicketRow{row}, 2); err == nil {
			t.Fatalf("expected issue key %q to be rejected", row.IssueKey)
		}
	}
}

func TestBuildPlannedUpdates(t *testing.T) {
	originalIssue := map[string]bigquery.Value{
		"id":  "old-1",
		"key": "EXAMPLE-1",
	}
	originalRow := map[string]bigquery.Value{
		"summary": "Example summary",
		"issue":   originalIssue,
	}
	rows := []TicketRow{
		{Row: originalRow, IssueID: "old-1", IssueKey: "EXAMPLE-1"},
		{IssueID: "old-2", IssueKey: "EXAMPLE-2"},
		{IssueID: "old-3", IssueKey: "EXAMPLE-3"},
		{IssueID: "old-4", IssueKey: "EXAMPLE-4"},
		{IssueID: "old-5", IssueKey: "EXAMPLE-6"},
	}
	issues := map[string]jira.IssueWithProperties{
		"EXAMPLE-1": {
			Issue:      jiraBaseClient.Issue{ID: "new-1", Key: "EXAMPLE-1"},
			Properties: map[string]any{jira.CustomerCaseCountProperty: map[string]any{"count": 42}},
		},
		"EXAMPLE-2": {
			Issue:      jiraBaseClient.Issue{ID: "new-2", Key: "EXAMPLE-2"},
			Properties: map[string]any{},
		},
		"EXAMPLE-4": {
			Issue:      jiraBaseClient.Issue{ID: "old-4", Key: "EXAMPLE-5"},
			Properties: map[string]any{jira.CustomerCaseCountProperty: map[string]any{"count": 7}},
		},
		"EXAMPLE-6": {
			Issue:      jiraBaseClient.Issue{ID: "new-6", Key: "EXAMPLE-6"},
			Properties: map[string]any{},
		},
	}

	recordCreated := time.Date(2026, time.December, 14, 12, 0, 0, 0, time.UTC)
	updates, missing, err := buildPlannedUpdates(rows, issues, recordCreated, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 4 ||
		updates[0].IssueID != "new-1" || updates[0].IssueKey != "EXAMPLE-1" || updates[0].Count != 42 ||
		updates[1].IssueID != "new-2" || updates[1].IssueKey != "EXAMPLE-2" || updates[1].Count != 0 ||
		updates[2].IssueID != "old-4" || updates[2].IssueKey != "EXAMPLE-4" || updates[2].Count != 7 ||
		updates[3].IssueID != "new-6" || updates[3].IssueKey != "EXAMPLE-6" || updates[3].Count != 0 ||
		!updates[0].RecordCreated.Equal(recordCreated) {
		t.Fatalf("unexpected updates: %+v", updates)
	}
	if !reflect.DeepEqual(missing, []string{"EXAMPLE-3"}) {
		t.Fatalf("unexpected missing issues: %v", missing)
	}
	if issue := updates[0].Row["issue"].(map[string]bigquery.Value); issue["id"] != "new-1" || issue["key"] != "EXAMPLE-1" {
		t.Fatalf("expected corrected issue fields, got: %+v", issue)
	}
	if !reflect.DeepEqual(originalIssue, map[string]bigquery.Value{"id": "old-1", "key": "EXAMPLE-1"}) {
		t.Fatalf("expected original issue record to remain unchanged, got: %+v", originalIssue)
	}
	if !reflect.DeepEqual(originalRow, map[string]bigquery.Value{"summary": "Example summary", "issue": originalIssue}) {
		t.Fatalf("expected original row to remain unchanged, got: %+v", originalRow)
	}

	issues["EXAMPLE-2"].Properties[jira.CustomerCaseCountProperty] = map[string]any{"count": -1}
	if _, _, err := buildPlannedUpdates(rows, issues, recordCreated, false); err == nil {
		t.Fatal("expected invalid customer case count to be rejected")
	}
}

func TestBuildPlannedUpdatesZeroMissing(t *testing.T) {
	rows := []TicketRow{{IssueID: "old-1", IssueKey: "EXAMPLE-1"}}
	recordCreated := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)

	updates, missing, err := buildPlannedUpdates(rows, map[string]jira.IssueWithProperties{}, recordCreated, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].IssueID != "old-1" || updates[0].IssueKey != "EXAMPLE-1" || updates[0].Count != 0 {
		t.Fatalf("unexpected updates: %+v", updates)
	}
	if !updates[0].RecordCreated.Equal(recordCreated) {
		t.Fatalf("unexpected record creation time: %s", updates[0].RecordCreated)
	}
	if !reflect.DeepEqual(missing, []string{"EXAMPLE-1"}) {
		t.Fatalf("unexpected missing issues: %v", missing)
	}
}

func TestTicketRowFromBigQuery(t *testing.T) {
	row := map[string]bigquery.Value{
		"summary": "Example summary",
		"issue": map[string]bigquery.Value{
			"id":  "123",
			"key": "EXAMPLE-1",
		},
	}

	ticketRow, err := ticketRowFromBigQuery(row)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ticketRow.Row, row) || ticketRow.IssueID != "123" || ticketRow.IssueKey != "EXAMPLE-1" {
		t.Fatalf("unexpected ticket row: %+v", ticketRow)
	}

	if _, err := ticketRowFromBigQuery(map[string]bigquery.Value{}); err == nil {
		t.Fatal("expected a row without an issue record to be rejected")
	}
}

func TestPlannedUpdateSave(t *testing.T) {
	originalCreated := time.Date(2026, time.December, 13, 12, 0, 0, 0, time.UTC)
	newCreated := time.Date(2026, time.December, 14, 12, 0, 0, 0, time.UTC)
	update := PlannedUpdate{
		TicketRow: TicketRow{
			Row: map[string]bigquery.Value{
				"record_created": originalCreated,
				"summary":        "Example summary",
				"issue": map[string]bigquery.Value{
					"id":  "123",
					"key": "EXAMPLE-1",
				},
			},
			IssueID:  "123",
			IssueKey: "EXAMPLE-1",
		},
		Count:         42,
		RecordCreated: newCreated,
	}

	row, insertID, err := update.Save()
	if err != nil {
		t.Fatal(err)
	}
	if row["record_created"] != newCreated || row["customer_case_count"] != 42 {
		t.Fatalf("unexpected saved row: %+v", row)
	}
	if row["summary"] != "Example summary" {
		t.Fatalf("expected original fields to be preserved, got: %+v", row)
	}
	if !reflect.DeepEqual(row["issue"], map[string]bigquery.Value{"id": "123", "key": "EXAMPLE-1"}) {
		t.Fatalf("expected original issue to be preserved, got: %+v", row["issue"])
	}
	if insertID != "customer-case-backfill:EXAMPLE-1" {
		t.Fatalf("unexpected insert ID: %q", insertID)
	}
}
