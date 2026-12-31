package domain

import "time"

type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskReserved  TaskStatus = "reserved"
	TaskNew       TaskStatus = "new"
	TaskDuplicate TaskStatus = "duplicate"
	TaskLimit     TaskStatus = "limit"
	TaskError     TaskStatus = "error"
)

func (s TaskStatus) IsFinal() bool {
	switch s {
	case TaskNew, TaskDuplicate, TaskLimit, TaskError:
		return true
	}
	return false
}

type Task struct {
	CheckID          int64
	PhonePosition    int
	Phone            Phone
	LaunchDeadlineAt time.Time
	Status           TaskStatus
}

func (t Task) CanLaunch(now time.Time) bool { return now.Before(t.LaunchDeadlineAt) }

func (t *Task) Reserve(quotaExpiresAt time.Time) {
	t.Status = TaskReserved
	if !quotaExpiresAt.IsZero() && quotaExpiresAt.Before(t.LaunchDeadlineAt) {
		t.LaunchDeadlineAt = quotaExpiresAt
	}
}
