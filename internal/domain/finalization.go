package domain

import "time"

// PendingFinalizationStatus uses only the evidence in the currently stored quota windows.
func (a Advertiser) PendingFinalizationStatus(deadline, now time.Time) TaskStatus {
	if a.Blocks(deadline) {
		return TaskLimit
	}
	if !now.Before(deadline) {
		return TaskError
	}
	return TaskPending
}
