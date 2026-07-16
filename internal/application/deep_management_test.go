package application

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestManagementPreviewTaskAndWorkerLifecycle(t *testing.T) {
	connector := &managementConnector{}
	service, _, resource := createManagementTestResource(t, connector)
	preview, err := service.PreviewManagementTask(context.Background(), PreviewManagementInput{
		Action: "enable", ResourceIDs: []string{resource.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Eligible != 1 || preview.Blocked != 0 || preview.Impact.InstanceCount != 1 || preview.ActionLabel != "启用渠道" {
		t.Fatalf("unexpected preview: %#v", preview)
	}
	task, err := service.CreateManagementTask(context.Background(), CreateManagementTaskInput{
		Action: "enable", ResourceIDs: []string{resource.ID}, ConcurrencyLimit: 1, Confirmed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != domain.ManagementTaskQueued || task.Summary.Total != 1 {
		t.Fatalf("unexpected created task: %#v", task)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { done <- service.RunManagementWorker(ctx, logger) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		current, getErr := service.GetManagementTask(context.Background(), task.ID)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if current.Status == domain.ManagementTaskSucceeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not finish: %#v", current)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("management worker did not stop")
	}
	if connector.actionCalls != 1 {
		t.Fatalf("management action calls = %d, want 1", connector.actionCalls)
	}
}

func TestManagementPreviewRejectsDuplicateSelectionAndBlockedCreate(t *testing.T) {
	service, _, resource := createManagementTestResource(t, &managementConnector{})
	if _, err := service.PreviewManagementTask(context.Background(), PreviewManagementInput{
		Action: "enable", ResourceIDs: []string{resource.ID, resource.ID},
	}); err == nil {
		t.Fatal("duplicate resource selection was accepted")
	}
	if _, err := service.CreateManagementTask(context.Background(), CreateManagementTaskInput{
		Action: "not-available", ResourceIDs: []string{resource.ID}, ConcurrencyLimit: 1, Confirmed: true,
	}); err == nil {
		t.Fatal("blocked management task was created")
	}
}
