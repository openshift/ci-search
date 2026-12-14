package jiraticketbackfill

import (
	"time"

	"cloud.google.com/go/bigquery"
)

type TicketRow struct {
	Row      map[string]bigquery.Value
	IssueID  string
	IssueKey string
}

type PlannedUpdate struct {
	TicketRow
	Count         int
	RecordCreated time.Time
}

func (u PlannedUpdate) Save() (map[string]bigquery.Value, string, error) {
	row := make(map[string]bigquery.Value, len(u.Row)+2)
	for key, value := range u.Row {
		row[key] = value
	}
	row["record_created"] = u.RecordCreated
	row["customer_case_count"] = u.Count

	return row, "customer-case-backfill:" + u.IssueKey, nil
}
