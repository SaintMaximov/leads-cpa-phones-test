package domain

import "time"

type Batch struct {
	AdvertiserID int64
	Tasks        []Task
}

// Prepare expires reservations at their launch deadline and returns the live phones once each.
func (b *Batch) Prepare(now time.Time) []Phone {
	var seen map[Phone]struct{}
	var phones []Phone
	for i := range b.Tasks {
		task := &b.Tasks[i]
		if task.Status != TaskReserved {
			continue
		}
		if !task.CanLaunch(now) {
			task.Status = TaskError
			continue
		}
		if _, ok := seen[task.Phone]; ok {
			continue
		}
		if seen == nil {
			seen = make(map[Phone]struct{})
		}
		seen[task.Phone] = struct{}{}
		phones = append(phones, task.Phone)
	}
	return phones
}

func (b *Batch) HasExpiredReservation(now time.Time) bool {
	for i := range b.Tasks {
		task := &b.Tasks[i]
		if task.Status == TaskReserved && !task.CanLaunch(now) {
			return true
		}
	}
	return false
}

func (b *Batch) CompleteReserved(status TaskStatus) {
	for i := range b.Tasks {
		if b.Tasks[i].Status == TaskReserved {
			b.Tasks[i].Status = status
		}
	}
}

// ApplyResults reports whether any submitted phone lacked a reliable result.
func (b *Batch) ApplyResults(results map[Phone]Membership) (incomplete bool) {
	for i := range b.Tasks {
		task := &b.Tasks[i]
		if task.Status == TaskReserved {
			task.Status = results[task.Phone].TaskStatus()
			incomplete = incomplete || task.Status == TaskError
		}
	}
	return incomplete
}
