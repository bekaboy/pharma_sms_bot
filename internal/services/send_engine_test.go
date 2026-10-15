package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A 4xx is a malformed request, an invalid number or a bad key. None of those
// change on a second attempt, so retrying is pure cost against a paid endpoint --
// the old code retried all three times, including "invalid phone number".
func TestRetryableErrorClassification(t *testing.T) {
	cases := []struct {
		status int
		want   bool
		why    string
	}{
		{400, false, "malformed request"},
		{401, false, "bad api key"},
		{403, false, "forbidden"},
		{404, false, "unknown route"},
		{422, false, "invalid phone number"},
		{408, true, "request timeout"},
		{429, true, "throttled"},
		{500, true, "upstream error"},
		{502, true, "bad gateway"},
		{503, true, "unavailable"},
		{504, true, "gateway timeout"},
	}
	for _, tc := range cases {
		err := &APIError{StatusCode: tc.status, Body: "x"}
		if got := err.Retryable(); got != tc.want {
			t.Errorf("status %d: Retryable() = %v, want %v (%s)", tc.status, got, tc.want, tc.why)
		}
	}
}

func TestRetryableErrorTransport(t *testing.T) {
	// No response arrived, so the request is worth retrying -- and the outcome is
	// ambiguous, which is why the ledger must not blindly resend.
	err := &TransportError{Err: errors.New("connection reset")}
	if !RetryableError(err) {
		t.Error("a transport failure should be retryable")
	}
	if !AmbiguousDelivery(err) {
		t.Error("a transport failure leaves the outcome unknown")
	}
}

func TestRetryableErrorContext(t *testing.T) {
	// The caller's cancellation is not something to retry around.
	if RetryableError(context.Canceled) {
		t.Error("context.Canceled must not be retried")
	}
	if RetryableError(context.DeadlineExceeded) {
		t.Error("context.DeadlineExceeded must not be retried")
	}
}

func TestRetryableErrorUnknownDefaultsPermanent(t *testing.T) {
	// An unrecognised failure against a paid endpoint must not produce a retry
	// loop; erring towards "do not retry" is the safe default.
	if RetryableError(errors.New("something unexpected")) {
		t.Error("an unclassified error must not be retried")
	}
	if RetryableError(nil) {
		t.Error("nil must not be retryable")
	}
}

func TestAmbiguousOnlyForTransport(t *testing.T) {
	// A definite 4xx is not ambiguous: the API rejected the request.
	if AmbiguousDelivery(&APIError{StatusCode: 422}) {
		t.Error("a 4xx rejection is not an ambiguous delivery")
	}
}

// A transport failure means the message may have been accepted, so the failure
// reason handed to the operator has to say so rather than claiming a definite
// failure the ledger may later contradict.
func TestTransportErrorPreservesCause(t *testing.T) {
	cause := errors.New("i/o timeout")
	err := &TransportError{Err: cause}
	if !errors.Is(err, cause) {
		t.Error("the underlying cause must be unwrappable")
	}
	if err.Error() != "i/o timeout" {
		t.Errorf("Error() = %q", err.Error())
	}
}

// The 2048 limit is a BYTE count: the API validates with govalidator's "max"
// rule, which is reflect.Value.Len(). Counting runes would let a message through
// that the API then rejects.
func TestSendRejectsOversizedContentInBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the request must not be sent for oversized content")
	}))
	defer srv.Close()

	c := NewHTTPSMSClient(srv.URL, "k", "+251700000001")

	// Each rune is 3 bytes, so 700 runes is 2100 bytes: over the limit even
	// though it is well under 2048 characters.
	oversized := ""
	for i := 0; i < 700; i++ {
		oversized += "ስ"
	}
	if _, err := c.SendSMS(context.Background(), "+251700000000", oversized, ""); err == nil {
		t.Fatal("expected a 2100-byte message to be rejected")
	} else if !errors.As(err, new(*APIError)) {
		t.Errorf("expected a classified APIError, got %T: %v", err, err)
	}
}

// The pacer is shared across campaigns. A fresh limiter per campaign meant every
// campaign started with a full burst allowance, so the configured rate was a
// per-campaign figure rather than a platform-wide one.
func TestPacerIsSharedAcrossRuns(t *testing.T) {
	ResetSharedSendState()
	t.Cleanup(ResetSharedSendState)

	cfg := SenderConfig{PerSecond: 50, PauseEvery: 1 << 30, PauseFor: 0, DailyMax: 0, MaxRetries: 1}
	first := NewCampaignSender(nil, nil, cfg)
	second := NewCampaignSender(nil, nil, cfg)

	if first.pace != second.pace {
		t.Fatal("two senders built from the same config must share one pacer")
	}
	if first.budget != second.budget {
		t.Fatal("two senders must share one daily budget, or the cap resets per campaign")
	}
}

func TestSharedBudgetResetsWhenLimitChanges(t *testing.T) {
	ResetSharedSendState()
	t.Cleanup(ResetSharedSendState)

	a := NewCampaignSender(nil, nil, SenderConfig{DailyMax: 5000})
	b := NewCampaignSender(nil, nil, SenderConfig{DailyMax: 100})

	if a.budget == b.budget {
		t.Error("lowering the cap must take effect without waiting for a restart")
	}
	if b.budget.Remaining() > 100 {
		t.Errorf("budget should be capped at 100, remaining = %d", b.budget.Remaining())
	}
}

// The documented failure mode in config.go is a runaway retry burning a month's
// allowance in one run. A budget recreated per run made that entirely possible.
func TestBudgetConsumesAcrossSenders(t *testing.T) {
	ResetSharedSendState()
	t.Cleanup(ResetSharedSendState)

	cfg := SenderConfig{DailyMax: 3, PerSecond: 1000, PauseEvery: 1 << 30}
	a := NewCampaignSender(nil, nil, cfg)
	b := NewCampaignSender(nil, nil, cfg)

	// Spend two on the first "campaign".
	for i := 0; i < 2; i++ {
		if !a.budget.Allow() {
			t.Fatal("first two should be within budget")
		}
	}
	// The second campaign sees the same allowance, so only one is left.
	if !b.budget.Allow() {
		t.Fatal("the third send should still fit")
	}
	if b.budget.Allow() {
		t.Error("the fourth send must be refused; the budget did not carry across campaigns")
	}
}

func TestPacerNeverDisablesItself(t *testing.T) {
	// Integer division floors: a rate above the divisor would produce a zero
	// interval and remove pacing entirely.
	for _, perSecond := range []int{1, 2, 7, 60, 61, 1000, 100000} {
		p := NewPacer(perSecond, 1<<30, 0)
		if p.interval <= 0 {
			t.Errorf("perSecond=%d produced a %v interval, which disables pacing", perSecond, p.interval)
		}
	}
}

func TestPacerEnforcesInterval(t *testing.T) {
	p := NewPacer(20, 1<<30, 0) // 50ms between sends
	ctx := context.Background()

	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := p.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Three sends means two enforced gaps.
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond {
		t.Errorf("three paced sends took %v, expected at least ~100ms", elapsed)
	}
}

func TestPacerHonoursContextCancellation(t *testing.T) {
	p := NewPacer(1, 1<<30, 0) // 1s between sends
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_ = p.Wait(ctx) // first send is immediate
	if err := p.Wait(ctx); err == nil {
		t.Error("a cancelled context should abort the wait rather than sleeping")
	}
}

func TestPacerPausesOnInterval(t *testing.T) {
	p := NewPacer(1000, 2, 150*time.Millisecond)
	ctx := context.Background()

	start := time.Now()
	for i := 0; i < 2; i++ {
		if err := p.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("the periodic pause did not apply: %v", elapsed)
	}
}

func TestRequestIDIsTraceable(t *testing.T) {
	id := campaignMessageRequestID("camp-123", "+251911111111")
	if id != "cm:camp-123:+251911111111" {
		t.Errorf("request id = %q", id)
	}
	// It must be stable for the same recipient so a retry carries the same
	// label, which is what makes an ambiguous send traceable afterwards.
	if campaignMessageRequestID("camp-123", "+251911111111") != id {
		t.Error("the request id must be deterministic per campaign and recipient")
	}
}

func TestConcurrentOutcomeCounters(t *testing.T) {
	// The outcome counters are shared by the send goroutines; a lost update
	// would under-report a campaign's results to the operator.
	var (
		mu  sync.Mutex
		out SendOutcome
	)
	wg := sync.WaitGroup{}
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			atomicAddInt(&mu, &out.Sent, 1)
		}()
	}
	wg.Wait()
	if out.Sent != 100 {
		t.Errorf("Sent = %d, want 100", out.Sent)
	}
}

func TestErrorMessagesNameTheLimit(t *testing.T) {
	err := httpStatusErrorf(http.StatusUnprocessableEntity, "message is %d bytes, the API allows at most %d", 2100, 2048)
	if !strings.Contains(err.Error(), "2048") {
		t.Errorf("the error should name the limit, got %q", err.Error())
	}
	// It must be classified as permanent so it is never retried.
	if RetryableError(err) {
		t.Error("an oversize message is not fixable by retrying")
	}
}
