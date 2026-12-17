package jiraticketbackfill

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/openshift/ci-search/jira"
	bigqueryclient "github.com/openshift/ci-search/pkg/bigquery"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/api/iterator"
	"k8s.io/klog/v2"
	"sigs.k8s.io/prow/pkg/flagutil"
)

const (
	defaultDataset   = "jira_data"
	defaultTable     = "tickets"
	defaultView      = "tickets_dedup"
	defaultBatchSize = 250
)

type Options struct {
	jira flagutil.JiraOptions

	GoogleProjectID                    string
	GoogleServiceAccountCredentialFile string
	BigQueryDataset                    string
	BigQueryView                       string
	BigQueryTable                      string
	BatchSize                          int
	Limit                              int
	ZeroMissing                        bool
	DryRun                             bool
}

func NewJiraTicketBackfillCommand() *cobra.Command {
	o := &Options{}

	cmd := &cobra.Command{
		Use:   "jira-ticket-backfill",
		Short: "Backfill customer case counts into BigQuery ticket rows",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if err := o.Validate(ctx); err != nil {
				return err
			}
			return o.Run(ctx, cmd.OutOrStdout())
		},
	}

	o.AddFlags(cmd.Flags())

	return cmd
}

func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.GoogleProjectID, "google-project-id", os.Getenv("GOOGLE_PROJECT_ID"), "Google project name.")
	fs.StringVar(&o.GoogleServiceAccountCredentialFile, "google-service-account-credential-file", os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"), "location of a credential file described by https://cloud.google.com/docs/authentication/production")
	fs.StringVar(&o.BigQueryDataset, "bigquery-dataset", defaultDataset, "BigQuery dataset containing Jira ticket rows.")
	fs.StringVar(&o.BigQueryView, "bigquery-view", defaultView, "BigQuery view returning the latest row for each Jira ticket.")
	fs.StringVar(&o.BigQueryTable, "bigquery-table", defaultTable, "BigQuery table containing Jira ticket rows.")
	fs.IntVar(&o.BatchSize, "batch-size", defaultBatchSize, "Number of issues to query from Jira per request.")
	fs.IntVar(&o.Limit, "limit", 0, "Maximum number of BigQuery rows to inspect. Zero means no limit.")
	fs.BoolVar(&o.ZeroMissing, "zero-missing", false, "Write a zero customer case count for issues Jira cannot resolve.")
	fs.BoolVar(&o.DryRun, "dry-run", o.DryRun, "Print planned updates without inserting rows into BigQuery.")

	goFlagSet := flag.NewFlagSet("prowflags", flag.ContinueOnError)
	o.jira.AddFlags(goFlagSet)
	fs.AddGoFlagSet(goFlagSet)
}

func (o *Options) Validate(_ context.Context) error {
	if err := o.jira.Validate(false); err != nil {
		return err
	}
	if len(o.GoogleProjectID) == 0 {
		return errors.New("--google-project-id flag must be set")
	}
	if len(o.GoogleServiceAccountCredentialFile) == 0 {
		return errors.New("--google-service-account-credential-file flag must be set")
	}
	if o.BatchSize <= 0 || o.BatchSize > 250 {
		return errors.New("--batch-size must be between 1 and 250")
	}
	if o.Limit < 0 {
		return errors.New("--limit must be nonnegative")
	}
	return nil
}

func (o *Options) Run(ctx context.Context, output io.Writer) (err error) {
	started := time.Now()

	upstreamJiraClient, err := o.jira.Client()
	if err != nil {
		return fmt.Errorf("unable to create Jira client: %w", err)
	}
	jiraClient := &jira.Client{Client: upstreamJiraClient}

	bigQueryClient, err := bigqueryclient.NewBigQueryClient(ctx, o.GoogleProjectID, o.GoogleServiceAccountCredentialFile)
	if err != nil {
		return fmt.Errorf("unable to create BigQuery client: %w", err)
	}
	defer func() {
		closeErr := bigQueryClient.Close()
		if closeErr == nil {
			return
		}
		closeErr = fmt.Errorf("unable to close BigQuery client: %w", closeErr)
		if err == nil {
			err = closeErr
			return
		}
		klog.Errorf("%v", closeErr)
	}()

	rows, err := o.ticketRows(ctx, bigQueryClient)
	if err != nil {
		return err
	}
	klog.Infof("Found %d BigQuery rows without a customer case count", len(rows))

	batches, err := batchIssueKeys(rows, o.BatchSize)
	if err != nil {
		return err
	}

	inserted := 0
	missing := make([]string, 0)
	for batchIndex, issueKeys := range batches {
		klog.Infof("Querying Jira batch %d/%d with %d issues", batchIndex+1, len(batches), len(issueKeys))
		issues, err := jiraClient.ResolveIssuesWithPropertiesByKey(ctx, issueKeys, jira.CustomerCaseCountProperty)
		if err != nil {
			return fmt.Errorf("unable to query Jira batch %d: %w", batchIndex+1, err)
		}
		klog.Infof("Jira returned %d issues for batch %d/%d", len(issues), batchIndex+1, len(batches))

		start := batchIndex * o.BatchSize
		end := min(start+o.BatchSize, len(rows))
		batchUpdates, batchMissing, err := buildPlannedUpdates(rows[start:end], issues, time.Now().UTC(), o.ZeroMissing)
		if err != nil {
			return err
		}

		if err := printPlannedUpdates(output, batchUpdates); err != nil {
			return err
		}
		if !o.DryRun && len(batchUpdates) > 0 {
			if err := bigQueryClient.WriteRows(ctx, o.BigQueryDataset, o.BigQueryTable, batchUpdates); err != nil {
				return fmt.Errorf("unable to insert BigQuery batch %d: %w", batchIndex+1, err)
			}
			inserted += len(batchUpdates)
			klog.Infof("Inserted %d BigQuery rows for Jira batch %d/%d", len(batchUpdates), batchIndex+1, len(batches))
		}
		missing = append(missing, batchMissing...)
	}
	if len(missing) > 0 {
		if o.ZeroMissing {
			if o.DryRun {
				klog.Warningf("Would write a zero customer case count for %d Jira-unresolved issues: %v", len(missing), missing)
			} else {
				klog.Warningf("Wrote a zero customer case count for %d Jira-unresolved issues: %v", len(missing), missing)
			}
		} else {
			klog.Warningf("No valid Jira customer case count for %d issues: %v", len(missing), missing)
		}
	}

	if o.DryRun {
		klog.Infof("Dry run complete; no BigQuery rows were inserted")
	} else {
		klog.Infof("Inserted %d BigQuery rows", inserted)
	}
	klog.Infof("Jira ticket backfill completed in %s", time.Since(started))
	return nil
}

func printPlannedUpdates(output io.Writer, updates []PlannedUpdate) error {
	for _, update := range updates {
		if _, err := fmt.Fprintf(output, "PLANNED customer_case_count=%d issue_id=%s issue_key=%s\n", update.Count, update.IssueID, update.IssueKey); err != nil {
			return fmt.Errorf("unable to print planned updates: %w", err)
		}
	}
	return nil
}

func (o *Options) ticketRows(ctx context.Context, client *bigqueryclient.Client) ([]TicketRow, error) {
	queryText, err := buildTicketQuery(o.GoogleProjectID, o.BigQueryDataset, o.BigQueryView, o.Limit)
	if err != nil {
		return nil, err
	}

	query := client.Query(queryText)
	rowIterator, err := query.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("unable to read BigQuery ticket rows: %w", err)
	}

	rows := make([]TicketRow, 0)
	for {
		var row map[string]bigquery.Value
		if err := rowIterator.Next(&row); err != nil {
			if errors.Is(err, iterator.Done) {
				break
			}
			return nil, fmt.Errorf("unable to scan BigQuery ticket row: %w", err)
		}
		ticketRow, err := ticketRowFromBigQuery(row)
		if err != nil {
			return nil, err
		}
		rows = append(rows, ticketRow)
	}
	return rows, nil
}
