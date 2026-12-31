package advertiser

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestCheckInheritsAndReplacesRules(t *testing.T) {
	path := writeConfig(t, `
default:
  duplicate_suffixes: [2]
  unknown_suffixes: [9]
advertisers:
  - id: 2
    duplicate_suffixes: [7]
  - id: 3
    duplicate_suffixes: []
    unknown_suffixes: []
`)
	client, err := Load(path)
	require.NoError(t, err)
	phones := []domain.Phone{"70000000002", "70000000007", "70000000009"}
	for _, tc := range []struct {
		id   int64
		want []domain.Membership
	}{
		{1, []domain.Membership{domain.MembershipPresent, domain.MembershipAbsent, domain.MembershipUnknown}},
		{2, []domain.Membership{domain.MembershipAbsent, domain.MembershipPresent, domain.MembershipUnknown}},
		{3, []domain.Membership{domain.MembershipAbsent, domain.MembershipAbsent, domain.MembershipAbsent}},
	} {
		got, err := client.Check(t.Context(), tc.id, phones)
		require.NoError(t, err)
		require.Equal(t, map[domain.Phone]domain.Membership{
			phones[0]: tc.want[0], phones[1]: tc.want[1], phones[2]: tc.want[2],
		}, got, "advertiser %d", tc.id)
	}
}

func TestLoadRejectsInvalidRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"missing default", "advertisers: []\n"},
		{"duplicate advertiser", "default: {}\nadvertisers: [{id: 1}, {id: 1}]\n"},
		{"out of range suffix", "default: {unknown_suffixes: [10]}\n"},
		{"fractional suffix", "default: {duplicate_suffixes: [9.5]}\n"},
		{"misspelled result rule", "default: {duplicate_suffix: [2]}\n"},
		{"inherited overlap", "default: {duplicate_suffixes: [2]}\nadvertisers: [{id: 1, unknown_suffixes: [2]}]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.yaml))
			require.Error(t, err)
		})
	}
}

func TestCheckUsesLoadedRulesUntilRestart(t *testing.T) {
	path := writeConfig(t, "default: {duplicate_suffixes: [2]}\n")
	before, err := Load(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("default: {duplicate_suffixes: [7]}\n"), 0600))
	after, err := Load(path)
	require.NoError(t, err)

	const phone domain.Phone = "70000000002"
	got, err := before.Check(t.Context(), 42, []domain.Phone{phone})
	require.NoError(t, err)
	require.Equal(t, domain.MembershipPresent, got[phone])
	got, err = after.Check(t.Context(), 42, []domain.Phone{phone})
	require.NoError(t, err)
	require.Equal(t, domain.MembershipAbsent, got[phone])
}

func TestCheckReturnsWholeCallErrorsWithoutResults(t *testing.T) {
	client, err := Load(writeConfig(t, `
default: {duplicate_suffixes: [2], error: unavailable}
advertisers:
  - id: 1
    error: rate_limited
  - id: 2
    error: ""
`))
	require.NoError(t, err)
	const phone domain.Phone = "70000000002"
	phones := []domain.Phone{phone}
	got, err := client.Check(t.Context(), 1, phones)
	require.ErrorIs(t, err, domain.ErrRateLimited)
	require.Empty(t, got)
	got, err = client.Check(t.Context(), 42, phones)
	require.Error(t, err)
	require.NotErrorIs(t, err, domain.ErrRateLimited)
	require.Empty(t, got)
	got, err = client.Check(t.Context(), 2, phones)
	require.NoError(t, err)
	require.Equal(t, domain.MembershipPresent, got[phone])
}

func TestCheckDelayRespectsContext(t *testing.T) {
	client, err := Load(writeConfig(t, "default: {delay: 5s, error: rate_limited}\n"))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	got, err := client.Check(ctx, 1, []domain.Phone{"70000000001"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, got)
}

func TestConflictingMembershipStaysUnknown(t *testing.T) {
	const phone domain.Phone = "70000000001"
	results := map[domain.Phone]domain.Membership{}
	recordMembership(results, phone, domain.MembershipPresent)
	recordMembership(results, phone, domain.MembershipAbsent)
	recordMembership(results, phone, domain.MembershipAbsent)
	require.Equal(t, map[domain.Phone]domain.Membership{phone: domain.MembershipUnknown}, results)
}

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "advertiser_mock.yaml")
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	return path
}
