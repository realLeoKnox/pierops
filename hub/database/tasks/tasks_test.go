package tasks

import (
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
)

func TestClearTaskResultsByTimeBeforeUsesUTCTimeValue(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:task_cleanup_time?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()

	taskID := "task-cleanup-time"
	if err := db.Create(&models.Task{TaskId: taskID, Command: "true"}).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}
	cutoff := time.Date(2026, 7, 17, 12, 0, 0, 123456789, time.UTC)
	results := []models.TaskResult{
		{TaskId: taskID, Client: "old", CreatedAt: cutoff.Add(-time.Nanosecond)},
		{TaskId: taskID, Client: "boundary", CreatedAt: cutoff},
		{TaskId: taskID, Client: "new", CreatedAt: cutoff.Add(time.Nanosecond)},
	}
	if err := db.Create(&results).Error; err != nil {
		t.Fatalf("create task results: %v", err)
	}

	localCutoff := cutoff.In(time.FixedZone("UTC+8", 8*60*60))
	if err := ClearTaskResultsByTimeBefore(localCutoff); err != nil {
		t.Fatalf("clear task results: %v", err)
	}
	var remaining []models.TaskResult
	if err := db.Where("task_id = ?", taskID).Order("created_at").Find(&remaining).Error; err != nil {
		t.Fatalf("load remaining results: %v", err)
	}
	if len(remaining) != 2 || remaining[0].Client != "boundary" || remaining[1].Client != "new" {
		t.Fatalf("remaining results = %#v, want boundary and new", remaining)
	}
}

func TestGetAllPingTasksOrdersByWeightThenID(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:ping_task_order?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()

	tasks := []models.PingTask{
		{Name: "third", Weight: 2, Type: "icmp", Target: "third.example", Interval: 60},
		{Name: "first", Weight: 0, Type: "icmp", Target: "first.example", Interval: 60},
		{Name: "second", Weight: 0, Type: "icmp", Target: "second.example", Interval: 60},
	}
	if err := db.Create(&tasks).Error; err != nil {
		t.Fatalf("create ping tasks: %v", err)
	}

	ordered, err := GetAllPingTasks()
	if err != nil {
		t.Fatalf("get ordered ping tasks: %v", err)
	}
	if len(ordered) != len(tasks) {
		t.Fatalf("ordered ping task count = %d, want %d", len(ordered), len(tasks))
	}
	if ordered[0].Id != tasks[1].Id || ordered[1].Id != tasks[2].Id || ordered[2].Id != tasks[0].Id {
		t.Fatalf("ping task order = %#v, want ids [%d %d %d]", ordered, tasks[1].Id, tasks[2].Id, tasks[0].Id)
	}
}

func TestUpdatePingTaskOrderAllowsUnchangedWeights(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:ping_task_update_order?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()

	items := []models.PingTask{
		{Name: "first", Weight: 0, Type: "icmp", Target: "first.example", Interval: 60},
		{Name: "second", Weight: 1, Type: "icmp", Target: "second.example", Interval: 60},
	}
	if err := db.Create(&items).Error; err != nil {
		t.Fatalf("create ping tasks: %v", err)
	}

	if err := UpdatePingTaskOrder(map[uint]int{
		items[0].Id: 0,
		items[1].Id: 2,
	}); err != nil {
		t.Fatalf("update ping task order: %v", err)
	}

	var first, second models.PingTask
	if err := db.First(&first, items[0].Id).Error; err != nil {
		t.Fatalf("load first ping task: %v", err)
	}
	if err := db.First(&second, items[1].Id).Error; err != nil {
		t.Fatalf("load second ping task: %v", err)
	}
	if first.Weight != 0 || second.Weight != 2 {
		t.Fatalf("weights = [%d, %d], want [0, 2]", first.Weight, second.Weight)
	}
}

func TestGetPingTasksByClientOrdersByWeightThenID(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:ping_task_client_order?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()

	items := []models.PingTask{
		{Name: "third", Weight: 2, Clients: models.StringArray{"node-a"}, Type: "icmp", Target: "third.example", Interval: 60},
		{Name: "first", Weight: 0, Clients: models.StringArray{"node-a"}, Type: "icmp", Target: "first.example", Interval: 60},
		{Name: "other", Weight: 1, Clients: models.StringArray{"node-b"}, Type: "icmp", Target: "other.example", Interval: 60},
	}
	if err := db.Create(&items).Error; err != nil {
		t.Fatalf("create ping tasks: %v", err)
	}

	ordered := GetPingTasksByClient("node-a")
	if len(ordered) != 2 || ordered[0].Id != items[1].Id || ordered[1].Id != items[0].Id {
		t.Fatalf("ping task order = %#v, want ids [%d %d]", ordered, items[1].Id, items[0].Id)
	}
}

func TestTaskResultRejectsUnknownAndCrossNodeRequests(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:result_identity_test?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	task := "identity-bound-task"
	if err := CreateTask(task, []string{"node-a"}, "true"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTaskResult(task, "node-b", "forged", 0, time.Now()); err == nil {
		t.Fatal("cross-node result acknowledged")
	}
	if err := SaveTaskResult("unknown-task", "node-a", "forged", 0, time.Now()); err == nil {
		t.Fatal("unknown result acknowledged")
	}
	if err := SaveTaskResult(task, "node-a", "legitimate", 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	var result models.TaskResult
	if err := db.Where("task_id = ? AND client = ?", task, "node-a").First(&result).Error; err != nil || result.Result != "legitimate" {
		t.Fatal("result not bound to original node")
	}
}

func TestTaskAndPendingResultsCommitTogether(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:task-atomic?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	const id = "atomic-fixture"
	if err := CreateTask(id, []string{"same", "same"}, "true"); err == nil {
		t.Fatal("duplicate target accepted")
	}
	if err := db.Exec("CREATE TEMP TRIGGER rc1_reject_result BEFORE INSERT ON task_results WHEN NEW.task_id = 'atomic-fixture' BEGIN SELECT RAISE(ABORT, 'fixture'); END").Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TRIGGER IF EXISTS rc1_reject_result")
	if err := CreateTask(id, []string{"a", "b"}, "true"); err == nil {
		t.Fatal("missing insert failure")
	}
	for _, model := range []any{&models.Task{}, &models.TaskResult{}} {
		var count int64
		if err := db.Model(model).Where("task_id = ?", id).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("partial task rows: %d %v", count, err)
		}
	}
}

func TestTaskCompletionIsImmutableAndRetrySafe(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:task-completion?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	const id = "immutable-fixture"
	if err := CreateTask(id, []string{"a", "b"}, "true"); err != nil {
		t.Fatal(err)
	}
	defer db.Where("task_id = ?", id).Delete(&models.Task{})
	defer db.Where("task_id = ?", id).Delete(&models.TaskResult{})
	start := time.Now().UTC().Truncate(time.Second)
	later := start.Add(time.Minute)
	if err := SaveTaskResult(id, "a", "done", 0, start); err != nil {
		t.Fatal(err)
	}
	if err := SaveTaskResult(id, "a", "done", 0, later); err != nil {
		t.Fatal(err)
	}
	if SaveTaskResult(id, "a", "changed", 0, later) == nil || SaveTaskResult(id, "a", "done", 1, later) == nil {
		t.Fatal("conflicting completion accepted")
	}
	got, err := GetSpecificTaskResult(id, "a")
	if err != nil || got.FinishedAt == nil || !got.FinishedAt.Equal(start) || got.Result != "done" || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatal("completion changed")
	}
	if err := db.Create(&models.TaskResult{TaskId: id, Client: "a"}).Error; err != nil {
		t.Fatal(err)
	}
	if SaveTaskResult(id, "a", "changed", 1, later) == nil {
		t.Fatal("mixed legacy rows accepted")
	}
	if err := db.Create(&models.TaskResult{TaskId: id, Client: "b"}).Error; err != nil {
		t.Fatal(err)
	}
	if SaveTaskResult(id, "b", "ambiguous", 0, later) == nil {
		t.Fatal("duplicate legacy rows accepted")
	}
	var count int64
	if err := db.Model(&models.TaskResult{}).Where("task_id = ? AND client = ? AND finished_at IS NULL", id, "b").Count(&count).Error; err != nil || count != 2 {
		t.Fatal("ambiguous updates not rolled back")
	}
}
