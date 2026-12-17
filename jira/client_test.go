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

func TestIssuesWithPropertiesByIDRequestsLightweightFields(t *testing.T) {
	var requestedFields string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedFields = r.URL.Query().Get("fields")
		fmt.Fprint(w, `{
			"issues": [{"id": "123", "key": "EXAMPLE-1"}],
			"isLast": true
		}`)
	}))
	defer server.Close()

	jc, err := jiraClient.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{Client: jc}
	issues, err := client.IssuesWithPropertiesByID(context.Background(), []int{123})
	if err != nil {
		t.Fatal(err)
	}
	if requestedFields != "id,key" {
		t.Fatalf("expected lightweight Jira fields, got %q", requestedFields)
	}
	if len(issues) != 1 || issues[0].ID != "123" || issues[0].Key != "EXAMPLE-1" {
		t.Fatalf("unexpected Jira issues: %+v", issues)
	}
}

func TestIssuesWithPropertiesByIDFallsBackToIssueEndpoint(t *testing.T) {
	type request struct {
		path       string
		jql        string
		properties string
	}
	requests := make([]request, 0, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		requests = append(requests, request{
			path:       r.URL.Path,
			jql:        query.Get("jql"),
			properties: query.Get("properties"),
		})
		if r.URL.Path == "/rest/api/2/issue/789" {
			fmt.Fprint(w, `{
				"id": "789",
				"key": "EXAMPLE-3",
				"properties": {}
			}`)
			return
		}
		if query.Get("properties") == "" {
			fmt.Fprint(w, `{
				"issues": [{"id": "456", "key": "EXAMPLE-2"}],
				"isLast": true
			}`)
			return
		}
		fmt.Fprint(w, `{
			"issues": [{"id": "123", "key": "EXAMPLE-1", "properties": {"example-property": "example value"}}],
			"isLast": true
		}`)
	}))
	defer server.Close()

	jc, err := jiraClient.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{Client: jc}
	issues, err := client.IssuesWithPropertiesByID(
		context.Background(),
		[]int{123, 456, 789},
		"example-property",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 3 || issues[0].ID != "123" || issues[1].ID != "456" || issues[2].ID != "789" {
		t.Fatalf("unexpected Jira issues: %+v", issues)
	}
	if _, ok := PropertyValueFromIssue(&issues[1], "example-property"); ok {
		t.Fatal("expected search fallback issue to have no properties")
	}
	if _, ok := PropertyValueFromIssue(&issues[2], "example-property"); ok {
		t.Fatal("expected issue endpoint fallback issue to have no properties")
	}
	if len(requests) != 3 ||
		requests[0].path != "/rest/api/2/search/jql" ||
		requests[0].jql != "id IN (123,456,789)" || requests[0].properties != "example-property" ||
		requests[1].path != "/rest/api/2/search/jql" ||
		requests[1].jql != "id IN (456,789)" || requests[1].properties != "" ||
		requests[2].path != "/rest/api/2/issue/789" ||
		requests[2].properties != "example-property" {
		t.Fatalf("unexpected Jira requests: %+v", requests)
	}
}

func TestIssuesWithPropertiesByKeyFallsBackToIssueEndpoint(t *testing.T) {
	type request struct {
		path       string
		jql        string
		properties string
	}
	requests := make([]request, 0, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		requests = append(requests, request{
			path:       r.URL.Path,
			jql:        query.Get("jql"),
			properties: query.Get("properties"),
		})
		if r.URL.Path == "/rest/api/2/issue/EXAMPLE-3" {
			fmt.Fprint(w, `{
				"id": "789",
				"key": "EXAMPLE-3",
				"properties": {}
			}`)
			return
		}
		if query.Get("properties") == "" {
			fmt.Fprint(w, `{
				"issues": [{"id": "456", "key": "EXAMPLE-2"}],
				"isLast": true
			}`)
			return
		}
		fmt.Fprint(w, `{
			"issues": [{"id": "123", "key": "EXAMPLE-1", "properties": {"example-property": "example value"}}],
			"isLast": true
		}`)
	}))
	defer server.Close()

	jc, err := jiraClient.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{Client: jc}
	issues, err := client.IssuesWithPropertiesByKey(
		context.Background(),
		[]string{"EXAMPLE-1", "EXAMPLE-2", "EXAMPLE-3"},
		"example-property",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 3 || issues[0].Key != "EXAMPLE-1" || issues[1].Key != "EXAMPLE-2" || issues[2].Key != "EXAMPLE-3" {
		t.Fatalf("unexpected Jira issues: %+v", issues)
	}
	if issues[2].ID != "789" {
		t.Fatalf("expected corrected issue ID, got %q", issues[2].ID)
	}
	if _, ok := PropertyValueFromIssue(&issues[1], "example-property"); ok {
		t.Fatal("expected search fallback issue to have no properties")
	}
	if _, ok := PropertyValueFromIssue(&issues[2], "example-property"); ok {
		t.Fatal("expected issue endpoint fallback issue to have no properties")
	}
	if len(requests) != 3 ||
		requests[0].path != "/rest/api/2/search/jql" ||
		requests[0].jql != `key IN ("EXAMPLE-1","EXAMPLE-2","EXAMPLE-3")` || requests[0].properties != "example-property" ||
		requests[1].path != "/rest/api/2/search/jql" ||
		requests[1].jql != `key IN ("EXAMPLE-2","EXAMPLE-3")` || requests[1].properties != "" ||
		requests[2].path != "/rest/api/2/issue/EXAMPLE-3" ||
		requests[2].properties != "example-property" {
		t.Fatalf("unexpected Jira requests: %+v", requests)
	}
}

func TestResolveIssuesByKeyUsesIndividualLookupForMovedKeys(t *testing.T) {
	requests := make([]string, 0, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Path == "/rest/api/2/issue/OLD-1" {
			fmt.Fprint(w, `{"id": "123", "key": "NEW-1"}`)
			return
		}
		if r.URL.Path == "/rest/api/2/issue/GONE-1" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"issues": [{"id": "456", "key": "CURRENT-1"}], "isLast": true}`)
	}))
	defer server.Close()

	jc, err := jiraClient.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{Client: jc}
	issues, err := client.ResolveIssuesByKey(context.Background(), []string{"CURRENT-1", "OLD-1", "GONE-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 {
		t.Fatalf("expected two resolved issues, got %d", len(issues))
	}
	if issues["CURRENT-1"].ID != "456" || issues["CURRENT-1"].Key != "CURRENT-1" {
		t.Fatalf("unexpected current issue: %+v", issues["CURRENT-1"])
	}
	if issues["OLD-1"].ID != "123" || issues["OLD-1"].Key != "NEW-1" {
		t.Fatalf("unexpected moved issue: %+v", issues["OLD-1"])
	}
	if _, found := issues["GONE-1"]; found {
		t.Fatal("expected the missing issue to be omitted")
	}
	if len(requests) != 3 {
		t.Fatalf("unexpected requests: %v", requests)
	}
}

func TestResolveIssuesWithPropertiesByKeyPreservesRequestedKeys(t *testing.T) {
	requests := make([]string, 0, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Path == "/rest/api/2/issue/OLD-1" {
			fmt.Fprintf(w, `{
				"id": "123",
				"key": "NEW-1",
				"properties": {"%s": {"count": 42}}
			}`, CustomerCaseCountProperty)
			return
		}
		if r.URL.Path == "/rest/api/2/issue/GONE-1" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{
			"issues": [
				{"id": "456", "key": "CURRENT-1", "properties": {}},
				{"id": "123", "key": "NEW-1", "properties": {}}
			],
			"isLast": true
		}`)
	}))
	defer server.Close()

	jc, err := jiraClient.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{Client: jc}
	issues, err := client.ResolveIssuesWithPropertiesByKey(
		context.Background(),
		[]string{"CURRENT-1", "OLD-1", "GONE-1"},
		CustomerCaseCountProperty,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 {
		t.Fatalf("expected two resolved issues, got %d", len(issues))
	}
	if issues["CURRENT-1"].ID != "456" || issues["CURRENT-1"].Key != "CURRENT-1" {
		t.Fatalf("unexpected current issue: %+v", issues["CURRENT-1"])
	}
	if issues["OLD-1"].ID != "123" || issues["OLD-1"].Key != "NEW-1" {
		t.Fatalf("unexpected moved issue: %+v", issues["OLD-1"])
	}
	movedIssue := issues["OLD-1"]
	count, err := CustomerCaseCountFromIssue(&movedIssue)
	if err != nil {
		t.Fatal(err)
	}
	if count != 42 {
		t.Fatalf("expected moved issue count 42, got %d", count)
	}
	if _, found := issues["GONE-1"]; found {
		t.Fatal("expected the missing issue to be omitted")
	}
	if len(requests) != 3 {
		t.Fatalf("unexpected requests: %v", requests)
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
