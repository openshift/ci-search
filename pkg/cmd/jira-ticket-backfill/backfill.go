package jiraticketbackfill

import (
	"fmt"
	"regexp"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/openshift/ci-search/jira"
)

var (
	bigQueryIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	jiraIssueKey       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)
)

func buildTicketQuery(project, dataset, view string, limit int) (string, error) {
	for _, value := range []string{project, dataset, view} {
		if !bigQueryIdentifier.MatchString(value) {
			return "", fmt.Errorf("invalid BigQuery identifier %q", value)
		}
	}

	query := fmt.Sprintf(
		"SELECT * FROM `%s.%s.%s` WHERE customer_case_count IS NULL ORDER BY issue.key",
		project,
		dataset,
		view,
	)
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}
	return query, nil
}

func ticketRowFromBigQuery(row map[string]bigquery.Value) (TicketRow, error) {
	issue, ok := row["issue"].(map[string]bigquery.Value)
	if !ok {
		return TicketRow{}, fmt.Errorf("BigQuery row does not contain a valid issue record")
	}

	issueID, ok := issue["id"].(string)
	if !ok {
		issueID = ""
	}
	issueKey, ok := issue["key"].(string)
	if !ok || issueKey == "" {
		return TicketRow{}, fmt.Errorf("BigQuery row does not contain a valid issue key")
	}

	return TicketRow{
		Row:      row,
		IssueID:  issueID,
		IssueKey: issueKey,
	}, nil
}

type issueWithCount struct {
	issue *jira.IssueWithProperties
	count int
}

func buildPlannedUpdates(rows []TicketRow, issues map[string]jira.IssueWithProperties, recordCreated time.Time, zeroMissing bool) ([]PlannedUpdate, []string, error) {
	indexedIssues := make(map[string]issueWithCount, len(issues))
	for requestedKey := range issues {
		issue := issues[requestedKey]
		if issue.ID == "" {
			return nil, nil, fmt.Errorf("Jira issue %s does not have an id", issue.Key)
		}
		if issue.Key == "" {
			return nil, nil, fmt.Errorf("Jira issue %s does not have a key", issue.ID)
		}
		count, err := jira.CustomerCaseCountFromIssue(&issue)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid customer case count for Jira issue %s: %w", issue.ID, err)
		}
		indexedIssues[requestedKey] = issueWithCount{issue: &issue, count: count}
	}

	updates := make([]PlannedUpdate, 0, len(rows))
	missing := make([]string, 0)
	for _, row := range rows {
		entry, found := indexedIssues[row.IssueKey]
		if !found {
			missing = append(missing, row.IssueKey)
			if zeroMissing {
				correctedRow := copyTicketRow(row)
				updates = append(updates, PlannedUpdate{
					TicketRow:     correctedRow,
					Count:         0,
					RecordCreated: recordCreated,
				})
			}
			continue
		}
		issue := entry.issue
		correctedRow := copyTicketRow(row)
		setCorrectedIssueID(&correctedRow, issue.ID)
		updates = append(updates, PlannedUpdate{
			TicketRow:     correctedRow,
			Count:         entry.count,
			RecordCreated: recordCreated,
		})
	}
	return updates, missing, nil
}

func batchIssueKeys(rows []TicketRow, size int) ([][]string, error) {
	if size <= 0 {
		return nil, fmt.Errorf("batch size must be positive, got %d", size)
	}

	batches := make([][]string, 0, (len(rows)+size-1)/size)
	for start := 0; start < len(rows); start += size {
		end := min(start+size, len(rows))
		batch := make([]string, 0, end-start)
		for _, row := range rows[start:end] {
			if !jiraIssueKey.MatchString(row.IssueKey) {
				return nil, fmt.Errorf("invalid Jira issue key %q", row.IssueKey)
			}
			batch = append(batch, row.IssueKey)
		}
		batches = append(batches, batch)
	}
	return batches, nil
}

func copyTicketRow(row TicketRow) TicketRow {
	rowCopy := make(map[string]bigquery.Value, len(row.Row)+2)
	for key, value := range row.Row {
		rowCopy[key] = value
	}
	row.Row = rowCopy
	return row
}

func setCorrectedIssueID(row *TicketRow, issueID string) {
	issue := make(map[string]bigquery.Value)
	if existing, ok := row.Row["issue"].(map[string]bigquery.Value); ok {
		for key, value := range existing {
			issue[key] = value
		}
	}
	issue["id"] = issueID
	row.Row["issue"] = issue
	row.IssueID = issueID
}
