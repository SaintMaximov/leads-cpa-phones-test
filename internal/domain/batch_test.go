package domain

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBatch_Prepare(t *testing.T) {
	start := time.Unix(100, 0)
	first := start.Add(3 * time.Second)
	last := start.Add(5 * time.Second)
	const phone Phone = "70000000001"
	for _, tc := range []struct {
		name   string
		now    time.Time
		phones []Phone
		first  TaskStatus
		last   TaskStatus
	}{
		{"deduplicates live tasks", start, []Phone{phone}, TaskReserved, TaskReserved},
		{"keeps only live tasks", first, []Phone{phone}, TaskError, TaskReserved},
		{"nothing to send at final deadline", last, nil, TaskError, TaskError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch := Batch{Tasks: []Task{
				{Phone: phone, LaunchDeadlineAt: first, Status: TaskReserved},
				{Phone: phone, LaunchDeadlineAt: last, Status: TaskReserved},
				{Phone: "70000000002", LaunchDeadlineAt: last, Status: TaskPending},
				{Phone: phone, LaunchDeadlineAt: first, Status: TaskDuplicate},
			}}
			require.Equal(t, tc.phones, batch.Prepare(tc.now))
			require.Equal(t, []TaskStatus{tc.first, tc.last, TaskPending, TaskDuplicate}, taskStatuses(batch))
		})
	}
}

func TestBatch_ApplyResults_PartialResults(t *testing.T) {
	const missing = 53
	batch := Batch{Tasks: make([]Task, 100)}
	results := make(map[Phone]Membership, 99)
	for i := range batch.Tasks {
		phone := Phone(fmt.Sprintf("7%010d", i))
		batch.Tasks[i] = Task{Phone: phone, Status: TaskReserved}
		if i != missing {
			results[phone] = MembershipAbsent
		}
	}
	batch.ApplyResults(results)
	for i, task := range batch.Tasks {
		want := TaskNew
		if i == missing {
			want = TaskError
		}
		require.Equal(t, want, task.Status, "task %d", i)
	}
}

func TestBatch_ApplyResults_OnlyUpdatesReserved(t *testing.T) {
	results := map[Phone]Membership{
		"70000000001": MembershipPresent,
		"70000000002": MembershipUnknown,
		"70000000003": Membership(255),
		"70000000004": MembershipAbsent,
	}
	batch := Batch{Tasks: []Task{
		{Phone: "70000000001", Status: TaskReserved},
		{Phone: "70000000001", Status: TaskError},
		{Phone: "70000000001", Status: TaskReserved},
		{Phone: "70000000002", Status: TaskReserved},
		{Phone: "70000000003", Status: TaskReserved},
		{Phone: "70000000004", Status: TaskPending},
	}}
	batch.ApplyResults(results)
	require.Equal(t, []TaskStatus{TaskDuplicate, TaskError, TaskDuplicate, TaskError, TaskError, TaskPending}, taskStatuses(batch))
}

func TestBatch_CompleteReserved_PreservesExpiredTasks(t *testing.T) {
	now := time.Unix(100, 0)
	const phone Phone = "70000000001"
	batch := Batch{Tasks: []Task{
		{Phone: phone, LaunchDeadlineAt: now, Status: TaskReserved},
		{Phone: phone, LaunchDeadlineAt: now.Add(time.Second), Status: TaskReserved},
		{Phone: phone, Status: TaskPending},
	}}
	batch.Prepare(now)
	batch.CompleteReserved(TaskLimit)
	require.Equal(t, []TaskStatus{TaskError, TaskLimit, TaskPending}, taskStatuses(batch))
}

func taskStatuses(batch Batch) []TaskStatus {
	statuses := make([]TaskStatus, len(batch.Tasks))
	for i, task := range batch.Tasks {
		statuses[i] = task.Status
	}
	return statuses
}
