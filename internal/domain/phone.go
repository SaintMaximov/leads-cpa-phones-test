package domain

import "errors"

var ErrInvalidPhone = errors.New("invalid phone")

type Phone string

func ParsePhone(raw string) (Phone, error) {
	if len(raw) != 11 || raw[0] != '7' {
		return "", ErrInvalidPhone
	}
	for i := 1; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return "", ErrInvalidPhone
		}
	}
	return Phone(raw), nil
}
