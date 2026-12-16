package billing

import (
	"errors"
	"testing"
)

func TestStatusValid(t *testing.T) {
	cases := []struct {
		status Status
		want   bool
	}{
		{StatusPending, true},
		{StatusPaid, true},
		{StatusFailed, true},
		{StatusCancelled, true},
		{StatusRefunded, true},
		{Status(""), false},
		{Status("succeeded"), false},
		{Status("Paid"), false},
	}
	for _, tc := range cases {
		if got := tc.status.Valid(); got != tc.want {
			t.Errorf("Status(%q).Valid() = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestAttemptResultValid(t *testing.T) {
	cases := []struct {
		result AttemptResult
		want   bool
	}{
		{AttemptSucceeded, true},
		{AttemptFailed, true},
		{AttemptCancelled, true},
		{AttemptRefunded, true},
		{AttemptResult(""), false},
		{AttemptResult("pending"), false},
	}
	for _, tc := range cases {
		if got := tc.result.Valid(); got != tc.want {
			t.Errorf("AttemptResult(%q).Valid() = %v, want %v", tc.result, got, tc.want)
		}
	}
}

func TestIsUUID(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"11111111-1111-1111-1111-111111111111", true},
		{"ABCDEF01-2345-6789-abcd-ef0123456789", true},
		{"", false},
		{"not-a-uuid", false},
		{"11111111-1111-1111-1111-11111111111", false},
		{"11111111-1111-1111-1111-1111111111111", false},
		{"11111111111111111111111111111111", false},
		{"11111111-1111-1111-1111-11111111111g", false},
		{"1111111-11111-1111-1111-111111111111", false},
	}
	for _, tc := range cases {
		if got := isUUID(tc.in); got != tc.want {
			t.Errorf("isUUID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeCurrency(t *testing.T) {
	cases := []struct{ in, want string }{
		{" usd ", "USD"},
		{"eur", "EUR"},
		{"GBP", "GBP"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeCurrency(tc.in); got != tc.want {
			t.Errorf("normalizeCurrency(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidCurrency(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"USD", true},
		{"EUR", true},
		{"RUB", true},
		{"usd", false},
		{"US", false},
		{"USDD", false},
		{"U1D", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := validCurrency(tc.in); got != tc.want {
			t.Errorf("validCurrency(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestValidateIdempotencyKey(t *testing.T) {
	if got, err := validateIdempotencyKey("  key-1  "); err != nil || got != "key-1" {
		t.Errorf("valid key: got %q, err %v", got, err)
	}
	if _, err := validateIdempotencyKey("   "); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("blank key error = %v, want ErrInvalidInput", err)
	}
	long := make([]byte, maxIdempotencyKeyLength+1)
	for i := range long {
		long[i] = 'k'
	}
	if _, err := validateIdempotencyKey(string(long)); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("over-long key error = %v, want ErrInvalidInput", err)
	}
}

func TestNormalizeFailureReason(t *testing.T) {
	got, err := normalizeFailureReason("  declined  ")
	if err != nil || got == nil || *got != "declined" {
		t.Errorf("normalizeFailureReason = %v, %v; want \"declined\"", got, err)
	}
	empty, err := normalizeFailureReason("   ")
	if err != nil || empty != nil {
		t.Errorf("blank reason = %v, %v; want nil, nil", empty, err)
	}
	long := make([]rune, maxFailureReasonLength+1)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := normalizeFailureReason(string(long)); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("over-long reason error = %v, want ErrInvalidInput", err)
	}
}

func TestCanonicalRequestHashStableAndDistinct(t *testing.T) {
	a := canonicalRequestHash(CreatePaymentParams{
		PayerID: "p1", ViewingSessionID: "s1", AmountMinor: 599, Currency: "USD",
		IdempotencyKey: "k",
	})
	b := canonicalRequestHash(CreatePaymentParams{
		PayerID: "p1", ViewingSessionID: "s1", AmountMinor: 599, Currency: "USD",
		IdempotencyKey: "k",
	})
	if a != b {
		t.Errorf("hash is not deterministic: %q vs %q", a, b)
	}
	c := canonicalRequestHash(CreatePaymentParams{
		PayerID: "p1", ViewingSessionID: "s1", AmountMinor: 600, Currency: "USD",
		IdempotencyKey: "k",
	})
	if a == c {
		t.Error("hash did not change when the amount changed")
	}
}

func TestPgErrorCodeOnNonPgError(t *testing.T) {
	if got := pgErrorCode(errors.New("plain")); got != "" {
		t.Errorf("pgErrorCode(plain) = %q, want empty", got)
	}
	if isCheckViolation(errors.New("plain")) {
		t.Error("isCheckViolation(plain) = true, want false")
	}
	if isUniqueViolation(errors.New("plain")) {
		t.Error("isUniqueViolation(plain) = true, want false")
	}
	if isForeignKeyViolation(errors.New("plain")) {
		t.Error("isForeignKeyViolation(plain) = true, want false")
	}
}

// TestAttemptKindTransitions pins the state machine's source-status rules,
// which are enforced by both the Service and the database guard.
func TestAttemptKindTransitions(t *testing.T) {
	cases := []struct {
		name    string
		kind    attemptKind
		from    Status
		allowed bool
	}{
		{"success from pending", attemptSucceeded, StatusPending, true},
		{"success from failed", attemptSucceeded, StatusFailed, true},
		{"success from paid", attemptSucceeded, StatusPaid, false},
		{"success from refunded", attemptSucceeded, StatusRefunded, false},
		{"success from cancelled", attemptSucceeded, StatusCancelled, false},

		{"failure from pending", attemptFailed, StatusPending, true},
		{"failure from failed", attemptFailed, StatusFailed, true},
		{"failure from paid", attemptFailed, StatusPaid, false},

		{"cancel from pending", attemptCancelled, StatusPending, true},
		{"cancel from failed", attemptCancelled, StatusFailed, true},
		{"cancel from paid", attemptCancelled, StatusPaid, false},
		{"cancel from refunded", attemptCancelled, StatusRefunded, false},

		{"refund from paid", attemptRefunded, StatusPaid, true},
		{"refund from pending", attemptRefunded, StatusPending, false},
		{"refund from failed", attemptRefunded, StatusFailed, false},
		{"refund from refunded", attemptRefunded, StatusRefunded, false},
		{"refund from cancelled", attemptRefunded, StatusCancelled, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.kind.allowed(tc.from); got != tc.allowed {
				t.Errorf("allowed(%s) = %v, want %v", tc.from, got, tc.allowed)
			}
		})
	}
}

// TestAttemptKindTargets pins the resulting status of each operation.
func TestAttemptKindTargets(t *testing.T) {
	if attemptSucceeded.newStatus != StatusPaid {
		t.Errorf("success target = %q, want paid", attemptSucceeded.newStatus)
	}
	if attemptFailed.newStatus != StatusFailed {
		t.Errorf("failure target = %q, want failed", attemptFailed.newStatus)
	}
	if attemptCancelled.newStatus != StatusCancelled {
		t.Errorf("cancel target = %q, want cancelled", attemptCancelled.newStatus)
	}
	if attemptRefunded.newStatus != StatusRefunded {
		t.Errorf("refund target = %q, want refunded", attemptRefunded.newStatus)
	}
	// Only a successful simulated payment stamps paid_at (the Service derives
	// this from the result kind).
	if attemptSucceeded.result != AttemptSucceeded {
		t.Error("success kind must carry the succeeded result")
	}
	for _, k := range []attemptKind{attemptFailed, attemptCancelled, attemptRefunded} {
		if k.result == AttemptSucceeded {
			t.Errorf("operation %q must not be a success", k.scope)
		}
	}
}

// TestScopesAreDistinct guards that each operation kind has its own idempotency
// scope, so a key used for one operation never collides with another.
func TestScopesAreDistinct(t *testing.T) {
	scopes := []string{scopeCreate, scopePay, scopeFail, scopeCancel, scopeRefund}
	seen := make(map[string]bool, len(scopes))
	for _, s := range scopes {
		if seen[s] {
			t.Errorf("duplicate scope %q", s)
		}
		seen[s] = true
	}
}

func TestResolvePage(t *testing.T) {
	s := &Service{defaultPageSize: 20, maxPageSize: 100}

	page, err := s.resolvePage(0, 0)
	if err != nil || page.Limit != 20 || page.Offset != 0 {
		t.Errorf("default page = %+v, err %v", page, err)
	}
	if _, err := s.resolvePage(-1, 0); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("negative limit error = %v, want ErrInvalidInput", err)
	}
	if _, err := s.resolvePage(0, -1); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("negative offset error = %v, want ErrInvalidInput", err)
	}
	if _, err := s.resolvePage(101, 0); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("over-max limit error = %v, want ErrInvalidInput", err)
	}
}

func TestMapError(t *testing.T) {
	s := &Service{}
	cases := []struct {
		in   error
		want error
	}{
		{nil, nil},
		{errRowNotFound, ErrNotFound},
		{errInvalidTransition, ErrInvalidTransition},
		{errIdempotencyClash, ErrIdempotencyConflict},
		{errIdempotencyMissing, ErrIdempotencyConflict},
		{errUnknownPayer, ErrInvalidInput},
	}
	for _, tc := range cases {
		if got := s.mapError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("mapError(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
