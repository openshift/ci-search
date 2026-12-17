package main

import (
	"os"

	"github.com/openshift/ci-search/pkg/cmd/jira-ticket-backfill"
	"k8s.io/component-base/cli"
)

func main() {
	code := cli.Run(jiraticketbackfill.NewJiraTicketBackfillCommand())
	os.Exit(code)
}
