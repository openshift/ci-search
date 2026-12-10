package jira_watcher_controller

import (
	"errors"
	"testing"

	"k8s.io/client-go/util/workqueue"
)

func TestCompleteProcessedKeysRetriesOnlyFailedIssues(t *testing.T) {
	queue := workqueue.NewTypedRateLimitingQueueWithConfig(
		workqueue.DefaultTypedControllerRateLimiter[string](),
		workqueue.TypedRateLimitingQueueConfig[string]{Name: "TestJiraWatcherController"},
	)
	defer queue.ShutDown()
	controller := &JiraWatcherController{queue: queue}

	for _, issueID := range []string{"1", "2", "3"} {
		queue.Add(issueID)
	}

	keys := make([]string, 0, 3)
	for queue.Len() > 0 {
		key, _ := queue.Get()
		keys = append(keys, key)
	}

	controller.completeProcessedKeys(keys, map[string]error{
		"2": errors.New("sfdc unavailable"),
	})

	if actual := queue.NumRequeues("2"); actual != 1 {
		t.Fatalf("expected failed issue 2 to have one requeue, got %d", actual)
	}
	for _, issueID := range []string{"1", "3"} {
		if actual := queue.NumRequeues(issueID); actual != 0 {
			t.Fatalf("expected issue %s to have no requeues, got %d", issueID, actual)
		}
	}
}

func TestCustomerCaseCountCache(t *testing.T) {
	controller := &JiraWatcherController{}

	if _, cached := controller.cachedCustomerCaseCount("encrypted-count"); cached {
		t.Fatal("expected an unseen SFDC count to be uncached")
	}

	controller.cacheCustomerCaseCount("encrypted-count", 3)
	customerCaseCount, cached := controller.cachedCustomerCaseCount("encrypted-count")
	if !cached || customerCaseCount != 3 {
		t.Fatalf("expected cached SFDC count 3, got %d (cached=%t)", customerCaseCount, cached)
	}

	controller.cacheCustomerCaseCount("encrypted-zero-count", 0)
	customerCaseCount, cached = controller.cachedCustomerCaseCount("encrypted-zero-count")
	if !cached || customerCaseCount != 0 {
		t.Fatalf("expected cached zero SFDC count, got %d (cached=%t)", customerCaseCount, cached)
	}
}
