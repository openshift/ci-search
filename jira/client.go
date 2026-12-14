package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/klog/v2"

	jiraBaseClient "github.com/andygrunwald/go-jira"
	jiraClient "sigs.k8s.io/prow/pkg/jira"
)

const (
	IssueQaContactField       = "customfield_10470"
	IssueTargetVersionField   = "customfield_10855"
	IssueReleaseBlockerField  = "customfield_10847"
	CustomerCaseCountProperty = "sfdc-cases-counter"
)

// GetUnknownField will attempt to get the specified field from the Unknowns struct and unmarshal
// the value into the provided function. If the field is not set, the first return value of this
// function will return false.
func GetUnknownField(field string, issue *jiraBaseClient.Issue, fn func() any) (bool, error) {
	obj := fn()
	if issue.Fields == nil || issue.Fields.Unknowns == nil {
		return false, nil
	}
	unknownField, ok := issue.Fields.Unknowns[field]
	if !ok {
		return false, nil
	}
	if unknownField == nil {
		return false, nil
	}
	bytes, err := json.Marshal(unknownField)
	if err != nil {
		return true, fmt.Errorf("failed to process the custom field %s. Error : %v", field, err)
	}
	if err := json.Unmarshal(bytes, obj); err != nil {
		return true, fmt.Errorf("failed to unmarshal the json to struct for %s. Error: %v", field, err)
	}
	return true, nil
}

type SecurityLevel struct {
	Self        string `json:"self"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// GetIssueSecurityLevel returns the security level of an issue. If no security level
// is set for the issue, the returned SecurityLevel and error will both be nil and
// the issue will follow the default project security level.
func GetIssueSecurityLevel(issue *jiraBaseClient.Issue) (*SecurityLevel, error) {
	// TODO: Add field to the upstream go-jira package; if a security level exists, it is returned
	// as part of the issue fields
	// See https://github.com/andygrunwald/go-jira/issues/456
	var obj *SecurityLevel
	isSet, err := GetUnknownField("security", issue, func() any {
		obj = &SecurityLevel{}
		return obj
	})
	if !isSet {
		return nil, err
	}
	return obj, err
}

func GetIssueQaContact(issue *jiraBaseClient.Issue) (*jiraBaseClient.User, error) {
	var obj *jiraBaseClient.User
	isSet, err := GetUnknownField(IssueQaContactField, issue, func() any {
		obj = &jiraBaseClient.User{}
		return obj
	})
	if !isSet {
		return nil, err
	}
	return obj, err
}

func GetIssueTargetVersions(issue *jiraBaseClient.Issue) ([]*jiraBaseClient.Version, error) {
	var obj *[]*jiraBaseClient.Version
	isSet, err := GetUnknownField(IssueTargetVersionField, issue, func() any {
		obj = &[]*jiraBaseClient.Version{{}}
		return obj
	})
	if !isSet {
		return nil, err
	}
	return *obj, err
}

func IssueTargetVersionIDs(s jiraBaseClient.Issue) []string {
	var listOfTargetVersions []string
	targetVersions, err := GetIssueTargetVersions(&s)
	if err != nil {
		return nil
	}
	for _, element := range targetVersions {
		listOfTargetVersions = append(listOfTargetVersions, element.ID)
	}
	return listOfTargetVersions
}

type CustomField struct {
	Self     string `json:"self"`
	ID       string `json:"id"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled"`
}

func GetReleaseBlocker(issue *jiraBaseClient.Issue) (*CustomField, error) {
	var obj *CustomField
	isSet, err := GetUnknownField(IssueReleaseBlockerField, issue, func() any {
		obj = &CustomField{}
		return obj
	})
	if !isSet {
		return nil, err
	}
	return obj, err
}

func FilterPrivateIssues(issue *jiraBaseClient.Issue) bool {
	securityField, err := GetIssueSecurityLevel(issue)
	if err != nil {
		klog.Errorf("failed to get the security level for issue: %s", issue.ID)
		return false
	}
	// if the security field is not defined, the issue is not private
	if securityField == nil {
		return true
	}

	// the GetIssueSecurityLevel can return an empty struct, when the security field is not defined in the custom fields
	// TODO - we need to improve the GetIssueSecurityLevel method, if the field is not defined, we should return nil, not an empty struct
	if securityField.ID == "" {
		return true
	}

	// in the current state, we will filter out every issue with the security field defined, regardless of the
	// configuration
	return false
}

// TODO - currently unused jira field. check what is necessary, remove the rest. Move to the Jira client/plugin
// This might be moved to the Jira client
//func fixVersionJira(s jiraClient.Issue) []string {
//	var listOfFixedVersions []string
//	for _, element := range s.Fields.FixVersions {
//		listOfFixedVersions = append(listOfFixedVersions, element.Name)
//	}
//	return listOfFixedVersions
//}
//
//func versionsJira(s jiraClient.Issue) []string {
//	var listOfFixedVersions []string
//	for _, element := range s.Fields.AffectsVersions {
//		listOfFixedVersions = append(listOfFixedVersions, element.Name)
//	}
//	return listOfFixedVersions
//}
//
//func componentsJira(s jiraClient.Issue) []string {
//	var listOfFixedVersions []string
//	for _, element := range s.Fields.Components {
//		listOfFixedVersions = append(listOfFixedVersions, element.Name)
//	}
//	return listOfFixedVersions
//}

type Client struct {
	Client jiraClient.Client
}

func addTimeToJQL(t time.Time, jql string) string {
	if !t.IsZero() {
		// JQL "updated" accepts this format: "yyyy/MM/dd HH:mm"
		roundedTime := fmt.Sprintf("%d/%d/%d %d:%d", t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute())
		return fmt.Sprintf("(%s)&updated>='%s'", jql, roundedTime)
	}
	return jql
}
func (c *Client) IssueCommentsByID(ctx context.Context, issues ...int) ([]jiraBaseClient.Issue, error) {
	jqlQuery := fmt.Sprintf("id IN (%s)", jqlParseIds(issues))
	options := &jiraBaseClient.SearchOptionsV2{
		MaxResults: len(issues),
		Fields:     []string{"comment"},
	}
	return c.SearchIssuesWithPagination(ctx, jqlQuery, options)
}

type IssueWithProperties struct {
	jiraBaseClient.Issue
	Properties map[string]any `json:"properties"`
}

type searchResultWithProperties struct {
	Issues        []IssueWithProperties `json:"issues"`
	IsLast        bool                  `json:"isLast"`
	NextPageToken string                `json:"nextPageToken"`
}

func (c *Client) IssueCommentsWithPropertiesByID(ctx context.Context, issues []int, propertyKeys ...string) ([]IssueWithProperties, error) {
	return c.searchIssuesWithPropertiesByID(ctx, []string{"comment"}, issues, propertyKeys...)
}

func (c *Client) IssuesWithPropertiesByID(ctx context.Context, issues []int, propertyKeys ...string) ([]IssueWithProperties, error) {
	return c.searchIssuesWithPropertiesByID(ctx, []string{"id", "key"}, issues, propertyKeys...)
}

func (c *Client) IssuesWithPropertiesByKey(ctx context.Context, issueKeys []string, propertyKeys ...string) ([]IssueWithProperties, error) {
	return c.searchIssuesWithPropertiesByKey(ctx, []string{"id", "key"}, issueKeys, propertyKeys...)
}

// ResolveIssuesByKey returns the current Jira issue for each requested key.
// Batch search can resolve keys that are still current, but moved keys require
// an individual lookup because search returns only the issue's current key.
func (c *Client) ResolveIssuesByKey(ctx context.Context, issueKeys []string) (map[string]IssueWithProperties, error) {
	return c.resolveIssuesByKey(ctx, issueKeys, nil)
}

// ResolveIssuesWithPropertiesByKey returns the current Jira issue and requested
// properties for each requested key. The map is keyed by the requested key so
// historical keys that resolve to a new project key remain associated with the
// BigQuery row that requested them.
func (c *Client) ResolveIssuesWithPropertiesByKey(ctx context.Context, issueKeys []string, propertyKeys ...string) (map[string]IssueWithProperties, error) {
	return c.resolveIssuesByKey(ctx, issueKeys, propertyKeys)
}

func (c *Client) resolveIssuesByKey(ctx context.Context, issueKeys []string, propertyKeys []string) (map[string]IssueWithProperties, error) {
	if len(propertyKeys) > 5 {
		return nil, fmt.Errorf("jira search supports at most 5 issue properties, got %d", len(propertyKeys))
	}

	allIssues, err := c.searchIssuesByKey(ctx, []string{"id", "key"}, issueKeys, propertyKeys)
	if err != nil {
		return nil, err
	}

	requestedIssueKeys := make(map[string]struct{}, len(issueKeys))
	for _, issueKey := range issueKeys {
		requestedIssueKeys[issueKey] = struct{}{}
	}
	resolvedIssues := make(map[string]IssueWithProperties, len(issueKeys))
	for index := range allIssues {
		issue := allIssues[index]
		if issue.ID == "" || issue.Key == "" {
			return nil, fmt.Errorf("Jira search returned an issue without an id or key")
		}
		if _, found := requestedIssueKeys[issue.Key]; !found {
			continue
		}
		resolvedIssues[issue.Key] = issue
	}

	for _, requestedKey := range issueKeys {
		if _, found := resolvedIssues[requestedKey]; found {
			continue
		}
		issue, err := c.issueWithPropertiesByKey(ctx, []string{"id", "key"}, requestedKey, propertyKeys)
		if err != nil {
			return nil, err
		}
		if issue == nil {
			continue
		}
		if issue.ID == "" || issue.Key == "" {
			return nil, fmt.Errorf("Jira returned issue %s without an id or key", requestedKey)
		}
		resolvedIssues[requestedKey] = *issue
	}

	return resolvedIssues, nil
}

func (c *Client) searchIssuesWithPropertiesByID(ctx context.Context, fields []string, issues []int, propertyKeys ...string) ([]IssueWithProperties, error) {
	if len(propertyKeys) > 5 {
		return nil, fmt.Errorf("jira search supports at most 5 issue properties, got %d", len(propertyKeys))
	}

	allIssues, err := c.searchIssuesByID(ctx, fields, issues, propertyKeys)
	if err != nil {
		return nil, err
	}

	if len(propertyKeys) == 0 {
		return allIssues, nil
	}

	foundIssueIDs := make(map[string]struct{}, len(allIssues))
	for index := range allIssues {
		foundIssueIDs[allIssues[index].ID] = struct{}{}
	}

	missingIssueIDs := make([]int, 0)
	for _, issueID := range issues {
		if _, found := foundIssueIDs[strconv.Itoa(issueID)]; !found {
			missingIssueIDs = append(missingIssueIDs, issueID)
		}
	}
	if len(missingIssueIDs) == 0 {
		return allIssues, nil
	}

	fallbackIssues, err := c.searchIssuesByID(ctx, fields, missingIssueIDs, nil)
	if err != nil {
		return nil, err
	}
	allIssues = append(allIssues, fallbackIssues...)

	stillMissingIssueIDs := missingIssueIDsNotIn(fallbackIssues, missingIssueIDs)
	for _, issueID := range stillMissingIssueIDs {
		issue, err := c.issueWithPropertiesByID(ctx, fields, issueID, propertyKeys)
		if err != nil {
			return nil, err
		}
		if issue != nil {
			allIssues = append(allIssues, *issue)
		}
	}
	return allIssues, nil
}

func (c *Client) searchIssuesByID(ctx context.Context, fields []string, issues []int, propertyKeys []string) ([]IssueWithProperties, error) {
	jqlQuery := fmt.Sprintf("id IN (%s)", jqlParseIds(issues))
	var allIssues []IssueWithProperties
	var nextPageToken string

	for page := 1; ; page++ {
		req, err := c.Client.JiraClient().NewRequestWithContext(ctx, "GET", "/rest/api/2/search/jql", nil)
		if err != nil {
			return nil, err
		}
		query := req.URL.Query()
		query.Set("jql", jqlQuery)
		query.Set("maxResults", strconv.Itoa(len(issues)))
		query.Set("fields", strings.Join(fields, ","))
		if len(propertyKeys) > 0 {
			query.Set("properties", strings.Join(propertyKeys, ","))
		}
		if nextPageToken != "" {
			query.Set("nextPageToken", nextPageToken)
		}
		req.URL.RawQuery = query.Encode()

		result := &searchResultWithProperties{}
		resp, err := c.Client.JiraClient().Do(req, result)
		if resp != nil {
			defer resp.Body.Close()
		}
		if err != nil {
			return nil, fmt.Errorf("failed to search issues on page %d: %w", page, jiraClient.HandleJiraError(resp, err))
		}

		allIssues = append(allIssues, result.Issues...)
		if result.IsLast || result.NextPageToken == "" {
			break
		}
		nextPageToken = result.NextPageToken
	}

	return allIssues, nil
}

func (c *Client) searchIssuesWithPropertiesByKey(ctx context.Context, fields []string, issueKeys []string, propertyKeys ...string) ([]IssueWithProperties, error) {
	if len(propertyKeys) > 5 {
		return nil, fmt.Errorf("jira search supports at most 5 issue properties, got %d", len(propertyKeys))
	}

	allIssues, err := c.searchIssuesByKey(ctx, fields, issueKeys, propertyKeys)
	if err != nil {
		return nil, err
	}

	if len(propertyKeys) == 0 {
		return allIssues, nil
	}

	foundIssueKeys := make(map[string]struct{}, len(allIssues))
	for index := range allIssues {
		foundIssueKeys[allIssues[index].Key] = struct{}{}
	}

	missingIssueKeys := make([]string, 0)
	for _, issueKey := range issueKeys {
		if _, found := foundIssueKeys[issueKey]; !found {
			missingIssueKeys = append(missingIssueKeys, issueKey)
		}
	}
	if len(missingIssueKeys) == 0 {
		return allIssues, nil
	}

	fallbackIssues, err := c.searchIssuesByKey(ctx, fields, missingIssueKeys, nil)
	if err != nil {
		return nil, err
	}
	allIssues = append(allIssues, fallbackIssues...)

	stillMissingIssueKeys := missingIssueKeysNotIn(fallbackIssues, missingIssueKeys)
	for _, issueKey := range stillMissingIssueKeys {
		issue, err := c.issueWithPropertiesByKey(ctx, fields, issueKey, propertyKeys)
		if err != nil {
			return nil, err
		}
		if issue != nil {
			allIssues = append(allIssues, *issue)
		}
	}
	return allIssues, nil
}

func (c *Client) searchIssuesByKey(ctx context.Context, fields []string, issueKeys []string, propertyKeys []string) ([]IssueWithProperties, error) {
	jqlQuery := fmt.Sprintf("key IN (%s)", jqlParseKeys(issueKeys))
	var allIssues []IssueWithProperties
	var nextPageToken string

	for page := 1; ; page++ {
		req, err := c.Client.JiraClient().NewRequestWithContext(ctx, "GET", "/rest/api/2/search/jql", nil)
		if err != nil {
			return nil, err
		}
		query := req.URL.Query()
		query.Set("jql", jqlQuery)
		query.Set("maxResults", strconv.Itoa(len(issueKeys)))
		query.Set("fields", strings.Join(fields, ","))
		if len(propertyKeys) > 0 {
			query.Set("properties", strings.Join(propertyKeys, ","))
		}
		if nextPageToken != "" {
			query.Set("nextPageToken", nextPageToken)
		}
		req.URL.RawQuery = query.Encode()

		result := &searchResultWithProperties{}
		resp, err := c.Client.JiraClient().Do(req, result)
		if resp != nil {
			defer resp.Body.Close()
		}
		if err != nil {
			return nil, fmt.Errorf("failed to search issues on page %d: %w", page, jiraClient.HandleJiraError(resp, err))
		}

		allIssues = append(allIssues, result.Issues...)
		if result.IsLast || result.NextPageToken == "" {
			break
		}
		nextPageToken = result.NextPageToken
	}

	return allIssues, nil
}

func missingIssueIDsNotIn(issues []IssueWithProperties, requestedIssueIDs []int) []int {
	foundIssueIDs := make(map[string]struct{}, len(issues))
	for index := range issues {
		foundIssueIDs[issues[index].ID] = struct{}{}
	}

	missingIssueIDs := make([]int, 0)
	for _, issueID := range requestedIssueIDs {
		if _, found := foundIssueIDs[strconv.Itoa(issueID)]; !found {
			missingIssueIDs = append(missingIssueIDs, issueID)
		}
	}
	return missingIssueIDs
}

func missingIssueKeysNotIn(issues []IssueWithProperties, requestedIssueKeys []string) []string {
	foundIssueKeys := make(map[string]struct{}, len(issues))
	for index := range issues {
		foundIssueKeys[issues[index].Key] = struct{}{}
	}

	missingIssueKeys := make([]string, 0)
	for _, issueKey := range requestedIssueKeys {
		if _, found := foundIssueKeys[issueKey]; !found {
			missingIssueKeys = append(missingIssueKeys, issueKey)
		}
	}
	return missingIssueKeys
}

func (c *Client) issueWithPropertiesByID(ctx context.Context, fields []string, issueID int, propertyKeys []string) (*IssueWithProperties, error) {
	req, err := c.Client.JiraClient().NewRequestWithContext(ctx, "GET", fmt.Sprintf("/rest/api/2/issue/%d", issueID), nil)
	if err != nil {
		return nil, err
	}
	query := req.URL.Query()
	query.Set("fields", strings.Join(fields, ","))
	if len(propertyKeys) > 0 {
		query.Set("properties", strings.Join(propertyKeys, ","))
	}
	req.URL.RawQuery = query.Encode()

	result := &IssueWithProperties{}
	resp, err := c.Client.JiraClient().Do(req, result)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get issue %d: %w", issueID, jiraClient.HandleJiraError(resp, err))
	}
	return result, nil
}

func (c *Client) issueWithPropertiesByKey(ctx context.Context, fields []string, issueKey string, propertyKeys []string) (*IssueWithProperties, error) {
	req, err := c.Client.JiraClient().NewRequestWithContext(ctx, "GET", fmt.Sprintf("/rest/api/2/issue/%s", issueKey), nil)
	if err != nil {
		return nil, err
	}
	query := req.URL.Query()
	query.Set("fields", strings.Join(fields, ","))
	if len(propertyKeys) > 0 {
		query.Set("properties", strings.Join(propertyKeys, ","))
	}
	req.URL.RawQuery = query.Encode()

	result := &IssueWithProperties{}
	resp, err := c.Client.JiraClient().Do(req, result)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get issue %s: %w", issueKey, jiraClient.HandleJiraError(resp, err))
	}
	return result, nil
}

func (c *Client) SearchIssues(ctx context.Context, args SearchIssuesArgs) ([]jiraBaseClient.Issue, error) {
	searchOptions := &jiraBaseClient.SearchOptionsV2{}
	if args.MaxResults == 0 {
		searchOptions.MaxResults = 500
	} else {
		searchOptions.MaxResults = args.MaxResults
	}
	if len(args.IncludeFields) > 0 {
		searchOptions.Fields = issueInfoFields
	}
	return c.SearchIssuesWithPagination(ctx, addTimeToJQL(args.LastChangeTime, args.Jql), searchOptions)
}

func (c *Client) IssuesByID(ctx context.Context, issues ...int) ([]jiraBaseClient.Issue, error) {
	jql := fmt.Sprintf("id IN (%s)", jqlParseIds(issues))
	return c.SearchIssues(ctx, SearchIssuesArgs{IncludeFields: []string{"*all"}, Jql: jql})
}

type ClientError struct {
	Err Error
}

func (e *ClientError) Error() string {
	return e.Err.Message
}

func jqlParseIds(issues []int) string {
	var ids string
	for _, issue := range issues {
		if ids == "" {
			ids = fmt.Sprintf("%d", issue)
		} else {
			ids = fmt.Sprintf("%s,%d", ids, issue)
		}
	}
	return ids
}

func jqlParseKeys(issueKeys []string) string {
	quotedKeys := make([]string, 0, len(issueKeys))
	for _, issueKey := range issueKeys {
		escapedKey := strings.ReplaceAll(issueKey, `\`, `\\`)
		escapedKey = strings.ReplaceAll(escapedKey, `"`, `\"`)
		quotedKeys = append(quotedKeys, `"`+escapedKey+`"`)
	}
	return strings.Join(quotedKeys, ",")
}

// SearchIssuesWithPagination performs a paginated search using Jira API v3
// It properly handles pagination by following nextPageToken until all results are retrieved
func (c *Client) SearchIssuesWithPagination(ctx context.Context, jql string, options *jiraBaseClient.SearchOptionsV2) ([]jiraBaseClient.Issue, error) {
	var allIssues []jiraBaseClient.Issue
	var nextPageToken string
	pageNum := 1

	for {
		// Create search options for this page
		options.NextPageToken = nextPageToken

		// Debug: Log pagination details
		klog.V(6).Infof("Fetching page %d with pageSize=%d, nextPageToken='%s'", pageNum, options.MaxResults, nextPageToken)

		// Perform the search for this page
		issues, response, err := c.Client.SearchV2JqlWithContext(ctx, jql, options)
		if err != nil {
			return nil, fmt.Errorf("failed to search issues on page %d: %w", pageNum, err)
		}

		// Debug: Log results from this page
		klog.V(6).Infof("Page %d returned %d issues (total so far: %d)", pageNum, len(issues), len(allIssues)+len(issues))

		// Add issues from this page to our collection
		allIssues = append(allIssues, issues...)

		// Check if this is the last page using the isLast property from the response
		if response != nil && response.IsLast {
			klog.V(6).Infof("Reached last page - isLast=true, got %d issues on final page", len(issues))
			break
		}

		// Get the nextPageToken from the response for the next iteration
		if response != nil && response.NextPageToken != "" {
			nextPageToken = response.NextPageToken
			klog.V(6).Infof("Found nextPageToken: '%s'", nextPageToken)
		} else {
			// No nextPageToken means we've reached the last page
			klog.V(6).Infof("No nextPageToken found - reached last page")
			break
		}

		pageNum++
	}

	klog.V(6).Infof("Pagination complete - retrieved %d total issues across %d pages", len(allIssues), pageNum-1)
	return allIssues, nil
}

func PropertyValueFromIssue(issue *IssueWithProperties, propertyKey string) (any, bool) {
	if issue == nil {
		return nil, false
	}
	value, ok := issue.Properties[propertyKey]
	return value, ok
}

func CustomerCaseCountFromIssue(issue *IssueWithProperties) (int, error) {
	value, ok := PropertyValueFromIssue(issue, CustomerCaseCountProperty)
	if !ok {
		return 0, nil
	}

	propertyValue, err := unwrapPropertyValue(value, "value", "count")
	if err != nil {
		return 0, err
	}
	count, err := customerCaseCountFromValue(propertyValue)
	if err != nil {
		return 0, err
	}
	return count, nil
}

func customerCaseCountFromValue(value any) (int, error) {
	if value == nil {
		return 0, fmt.Errorf("invalid customer case count: null value")
	}

	encodedValue, err := json.Marshal(value)
	if err != nil {
		return 0, fmt.Errorf("invalid value for customer case count %v: %w", value, err)
	}

	var count int
	if err := json.Unmarshal(encodedValue, &count); err == nil {
		return nonNegativeCustomerCaseCount(count)
	}

	var countString string
	if err := json.Unmarshal(encodedValue, &countString); err != nil {
		return 0, fmt.Errorf("invalid value for customer case count %v", value)
	}

	count, err = strconv.Atoi(countString)
	if err != nil {
		return 0, fmt.Errorf("invalid value for customer case count %q: %w", countString, err)
	}
	return nonNegativeCustomerCaseCount(count)
}

func nonNegativeCustomerCaseCount(count int) (int, error) {
	if count < 0 {
		return 0, fmt.Errorf("invalid customer case count %d: must be nonnegative", count)
	}
	return count, nil
}

func unwrapPropertyValue(value any, candidateKeys ...string) (any, error) {
	valueMap, ok := value.(map[string]any)
	if !ok {
		return value, nil
	}

	keys := make([]string, 0, len(valueMap))
	for key := range valueMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, candidateKey := range candidateKeys {
		if nestedValue, ok := valueMap[candidateKey]; ok {
			return nestedValue, nil
		}
	}

	return nil, fmt.Errorf("property object has none of the expected keys %v; found keys %v", candidateKeys, keys)
}
