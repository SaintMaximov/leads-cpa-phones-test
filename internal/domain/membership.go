package domain

import "errors"

var ErrRateLimited = errors.New("advertiser rate limited the request")

type Membership uint8

const (
	MembershipUnknown Membership = iota
	MembershipPresent
	MembershipAbsent
)

func (m Membership) TaskStatus() TaskStatus {
	switch m {
	case MembershipPresent:
		return TaskDuplicate
	case MembershipAbsent:
		return TaskNew
	default:
		return TaskError
	}
}
