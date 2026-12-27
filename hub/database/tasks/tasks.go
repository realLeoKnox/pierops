package tasks

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
)

func CreateTask(taskId string, clients []string, command string) error {
	db := dbcore.GetDBInstance()
	// Create a new task in the database with clients as JSON array
	task := models.Task{
		TaskId:  taskId,
		Clients: models.StringArray(clients),
		Command: command,
	}
	if taskId == "" || len(clients) == 0 {
		return errors.New("task requires an ID and targets")
	}
	seen := make(map[string]bool, len(clients))
	var taskResults []models.TaskResult
	for _, client := range clients {
		if client == "" || seen[client] {
			return errors.New("empty or duplicate task target")
		}
		seen[client] = true
		taskResults = append(taskResults, models.TaskResult{
			TaskId:     taskId,
			Client:     client,
			Result:     "",
			ExitCode:   nil,
			FinishedAt: nil,
			CreatedAt:  time.Now().UTC(),
		})
	}
	// A task is dispatchable only when every target has a pending result.
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&task).Error; err != nil {
			return err
		}
		return tx.Create(&taskResults).Error
	})
}

func GetTaskByTaskId(taskId string) (*models.Task, error) {
	var task models.Task
	if err := dbcore.GetDBInstance().Where("task_id = ?", taskId).First(&task).Error; err != nil {
		return nil, err
	}
	return &task, nil
}
func GetTasksByClientId(clientId string) ([]models.Task, error) {
	var tasks []models.Task
	if err := dbcore.GetDBInstance().Where("clients LIKE ?", "%"+clientId+"%").Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

// Never preload the whole Client: task readers must not receive Agent tokens,
// private remarks, billing fields or other owner-managed metadata.
func taskClientInfo(db *gorm.DB) *gorm.DB {
	return db.Select("uuid", "name", "cpu_name", "cpu_cores", "arch", "os", "kernel_version", "mem_total", "disk_total", "version")
}

func GetSpecificTaskResult(taskId, clientId string) (*models.TaskResult, error) {
	var result models.TaskResult
	if err := dbcore.GetDBInstance().Preload("ClientInfo", taskClientInfo).Where("task_id = ? AND client = ?", taskId, clientId).First(&result).Error; err != nil {
		return nil, err
	}
	return &result, nil
}

func GetAllTasks() ([]models.Task, error) {
	var tasks []models.Task
	if err := dbcore.GetDBInstance().Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

func GetTaskResultsByTaskId(taskId string) ([]models.TaskResult, error) {
	var results []models.TaskResult
	if err := dbcore.GetDBInstance().Preload("ClientInfo", taskClientInfo).Where("task_id = ?", taskId).Find(&results).Error; err != nil {
		return nil, err
	}
	return results, nil
}
func SaveTaskResult(taskId, clientId, result string, exitCode int, timestamp time.Time) error {
	return dbcore.GetDBInstance().Transaction(func(tx *gorm.DB) error {
		update := tx.Model(&models.TaskResult{}).
			Where("task_id = ? AND client = ? AND finished_at IS NULL", taskId, clientId).
			Updates(map[string]any{"result": result, "exit_code": exitCode, "finished_at": timestamp.UTC()})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected > 0 {
			// Older databases may have both a completed and a pending row
			// for one target. In that case roll back even a single update.
			var count int64
			if err := tx.Model(&models.TaskResult{}).Where("task_id = ? AND client = ?", taskId, clientId).Count(&count).Error; err != nil {
				return err
			}
			if update.RowsAffected == 1 && count == 1 {
				return nil
			}
			return errors.New("ambiguous task result for authenticated node")
		}
		// Re-acknowledge an identical response without changing the original
		// completion time. A missing Agent timestamp may be filled by the Hub.
		var existing []models.TaskResult
		if err := tx.Where("task_id = ? AND client = ?", taskId, clientId).Limit(2).Find(&existing).Error; err != nil {
			return err
		}
		if len(existing) == 1 && existing[0].FinishedAt != nil && existing[0].ExitCode != nil && *existing[0].ExitCode == exitCode && existing[0].Result == result {
			return nil
		}
		return errors.New("unknown or conflicting task result for authenticated node")
	})
}

func ClearTaskResultsByTimeBefore(before time.Time) error {
	return dbcore.GetDBInstance().Where("created_at < ?", before.UTC()).Delete(&models.TaskResult{}).Error
}
