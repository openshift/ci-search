package jira

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"k8s.io/klog/v2"
	jiraClient "sigs.k8s.io/prow/pkg/jira"
)

func init() {
	klog.InitFlags(flag.CommandLine)
}

func TestCustomerCaseCountFromValue(t *testing.T) {
	for _, value := range []any{0, "0", 42, "42"} {
		count, err := customerCaseCountFromValue(value)
		if err != nil {
			t.Fatalf("expected %v to be valid: %v", value, err)
		}
		expected := 42
		if value == 0 || value == "0" {
			expected = 0
		}
		if count != expected {
			t.Fatalf("expected count %d for %v, got %d", expected, value, count)
		}
	}

	if _, err := customerCaseCountFromValue(nil); err == nil {
		t.Fatal("expected nil customer case count to be invalid")
	}

	for _, value := range []any{-1, "-1"} {
		if _, err := customerCaseCountFromValue(value); err == nil {
			t.Fatalf("expected negative customer case count %v to be invalid", value)
		}
	}
}

func TestPropertyValueFromIssue(t *testing.T) {
	issue := &IssueWithProperties{
		Properties: map[string]any{"example-property": "example value"},
	}

	value, ok := PropertyValueFromIssue(issue, "example-property")
	if !ok || value != "example value" {
		t.Fatalf("expected example property value, got %q (found=%t)", value, ok)
	}
	if _, ok := PropertyValueFromIssue(issue, "missing-property"); ok {
		t.Fatal("expected missing property not to be found")
	}
	if _, ok := PropertyValueFromIssue(nil, "example-property"); ok {
		t.Fatal("expected no property from a nil issue")
	}
}

func TestIssueCommentsWithPropertiesByIDReturnsRequestedProperties(t *testing.T) {
	var requestedFields, requestedProperties string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		requestedFields = query.Get("fields")
		requestedProperties = query.Get("properties")
		fmt.Fprintf(w, `{
			"issues": [{
				"id": "123",
				"fields": {"comment": {}},
				"properties": {"example-property": "example value", "%s": {"count": 42}}
			}],
			"isLast": true
		}`, CustomerCaseCountProperty)
	}))
	defer server.Close()

	jc, err := jiraClient.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{Client: jc}
	issues, err := client.IssueCommentsWithPropertiesByID(
		context.Background(),
		[]int{123},
		"example-property",
		CustomerCaseCountProperty,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 {
		t.Fatalf("expected one issue, got %d", len(issues))
	}
	exampleValue, ok := PropertyValueFromIssue(&issues[0], "example-property")
	if !ok || exampleValue != "example value" {
		t.Fatalf("expected example property value, got %q (found=%t)", exampleValue, ok)
	}

	customerCaseCount, err := CustomerCaseCountFromIssue(&issues[0])
	if err != nil {
		t.Fatal(err)
	}

	if requestedFields != "comment" || requestedProperties != "example-property,"+CustomerCaseCountProperty {
		t.Fatalf("unexpected issue property request: fields=%q properties=%q", requestedFields, requestedProperties)
	}
	if customerCaseCount != 42 {
		t.Fatalf("expected bound customer case count 42, got %d", customerCaseCount)
	}
}

func TestClient_IssuesByID(t *testing.T) {
	tokenData := os.Getenv("JIRA_API_KEY")
	if len(tokenData) == 0 {
		t.Skip("Must specified JIRA_API_KEY")
	}
	options := func(options *jiraClient.Options) {
		options.BearerAuth = func() (token string) {
			return string(bytes.TrimSpace([]byte(tokenData)))
		}
	}
	jc, _ := jiraClient.NewClient("https://issues.redhat.com", options)
	c := &Client{
		Client: jc,
	}
	got, err := c.IssuesByID(context.TODO(), 14585626)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 {
		t.Fatalf("%#v", got)
	}
	t.Logf("%#v", got[0])
}

func TestClient_IssuesCommentsByID(t *testing.T) {
	tokenData := os.Getenv("JIRA_API_KEY")
	if len(tokenData) == 0 {
		t.Skip("Must specified JIRA_API_KEY")
	}
	options := func(options *jiraClient.Options) {
		options.BearerAuth = func() (token string) {
			return string(bytes.TrimSpace([]byte(tokenData)))
		}
	}
	jc, _ := jiraClient.NewClient("https://issues.redhat.com", options)
	c := &Client{
		Client: jc,
	}

	got, err := c.IssueCommentsByID(context.TODO(), 14585626, 14585611)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%#v", got)
	}
	for _, comment := range got {
		if comment.Fields.Comments.Comments == nil {
			t.Fatalf("missing expected comments on issue %s", comment.ID)
		}
		t.Logf("%#v", comment.Fields.Comments.Comments)
	}
}

func TestClient_Search(t *testing.T) {
	tokenData := os.Getenv("JIRA_API_KEY")
	if len(tokenData) == 0 {
		t.Skip("Must specified JIRA_API_KEY")
	}
	options := func(options *jiraClient.Options) {
		options.BearerAuth = func() (token string) {
			return string(bytes.TrimSpace([]byte(tokenData)))
		}
	}
	jc, _ := jiraClient.NewClient("https://issues.redhat.com", options)
	c := &Client{
		Client: jc,
	}

	closeToNowTime := time.Unix(1647007769, 0)
	got, err := c.SearchIssues(context.TODO(), SearchIssuesArgs{
		LastChangeTime: closeToNowTime,
		Jql:            "project='OpenShift Continuous Release'&issueType=bug",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range got {
		if !time.Time(issue.Fields.Updated).After(closeToNowTime) {
			t.Fatal("Found issue with updated time after the LastChangeTime")
		}
	}
	t.Logf("%d issues after %s", len(got), closeToNowTime)
}
