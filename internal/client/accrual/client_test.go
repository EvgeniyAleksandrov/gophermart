package accrual_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/EvgeniyAleksandrov/gophermart/internal/client/accrual"
	"github.com/EvgeniyAleksandrov/gophermart/internal/model"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry/checke"
	"github.com/EvgeniyAleksandrov/gophermart/internal/service/retry/strategy"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestClientFetch(t *testing.T) {
	for name, tc := range map[string]struct {
		code        int
		body        string
		want        model.AccrualResult
		err         error
		serverError bool
	}{
		"processed": {
			body: `{"order":"18","status":"PROCESSED","accrual":12.345,"future":true}`,
			want: model.AccrualResult{Number: "18", Status: model.AccrualProcessed, Accrual: 1235},
		},
		"missing amount": {
			body: `{"order":"18","status":"PROCESSED"}`,
			want: model.AccrualResult{Number: "18", Status: model.AccrualProcessed},
		},
		"null amount": {
			body: `{"order":"18","status":"PROCESSED","accrual":null}`,
			want: model.AccrualResult{Number: "18", Status: model.AccrualProcessed},
		},
		"registered": {
			body: `{"order":"18","status":"REGISTERED","accrual":12}`,
			want: model.AccrualResult{Number: "18", Status: model.AccrualRegistered},
		},
		"processing": {
			body: `{"order":"18","status":"PROCESSING","accrual":12}`,
			want: model.AccrualResult{Number: "18", Status: model.AccrualProcessing},
		},
		"invalid": {
			body: `{"order":"18","status":"INVALID","accrual":12}`,
			want: model.AccrualResult{Number: "18", Status: model.AccrualInvalid},
		},
		"invalid negative": {
			body: `{"order":"18","status":"INVALID","accrual":-0.001}`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"processing overflow": {
			body: `{"order":"18","status":"PROCESSING","accrual":1e20}`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"string amount": {
			body: `{"order":"18","status":"PROCESSED","accrual":"1"}`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"wrong number": {
			body: `{"order":"19","status":"PROCESSED"}`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"unknown status": {
			body: `{"order":"18","status":"NEW"}`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"second value": {
			body: `{"order":"18","status":"PROCESSED"} {}`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"trailing junk": {
			body: `{"order":"18","status":"PROCESSED"} x`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"null object": {
			body: `null`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"bad json": {
			body: `{`,
			err:  model.ErrAccrualInvalidResponse,
		},
		"not registered": {
			code: 204,
			err:  model.ErrAccrualNotRegistered,
		},
		"unavailable": {
			code:        500,
			err:         model.ErrAccrualUnavailable,
			serverError: true,
		},
		"last server error": {
			code:        599,
			err:         model.ErrAccrualUnavailable,
			serverError: true,
		},
		"before server errors": {
			code: 499,
			err:  model.ErrAccrualUnavailable,
		},
		"after server errors": {
			code: 600,
			err:  model.ErrAccrualUnavailable,
		},
		"unexpected code": {
			code: 403,
			err:  model.ErrAccrualUnavailable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				require.Equal(t, "GET", r.Method)
				require.Equal(t, "/api/orders/18", r.URL.Path)
				require.Empty(t, r.Header.Get("Authorization"))
				if tc.code != 0 {
					w.WriteHeader(tc.code)
				}

				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			got, err := accrual.NewClient(server.URL+"/", server.Client(), oneAttempt(t), zap.NewNop()).
				Fetch(context.Background(), "18")
			require.Equal(t, 1, calls)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Equal(t, tc.serverError, errors.Is(err, model.ErrAccrualServerError))
				require.Zero(t, got)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestClientRateLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		header     string
		omitHeader bool
		want       time.Duration
		wantWarn   bool
	}{
		"zero": {
			header: "0",
		},
		"twenty": {
			header: "20",
			want:   20 * time.Second,
		},
		"sixty": {
			header: "60",
			want:   time.Minute,
		},
		"missing": {
			omitHeader: true,
			want:       20 * time.Second,
		},
		"empty": {
			want: 20 * time.Second,
		},
		"negative": {
			header:   "-1",
			want:     20 * time.Second,
			wantWarn: true,
		},
		"date": {
			header:   "Wed, 21 Oct 2015 07:28:00 GMT",
			want:     20 * time.Second,
			wantWarn: true,
		},
		"overflow": {
			header:   "9223372037",
			want:     20 * time.Second,
			wantWarn: true,
		},
		"huge": {
			header:   "9999999999999999999999999",
			want:     20 * time.Second,
			wantWarn: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if !tc.omitHeader {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(429)
			}))
			defer server.Close()

			core, logs := observer.New(zap.WarnLevel)
			_, err := accrual.NewClient(server.URL, server.Client(), oneAttempt(t), zap.New(core)).
				Fetch(context.Background(), "18")
			var limited *accrual.RateLimitError
			require.ErrorAs(t, err, &limited)
			require.Equal(t, tc.want, limited.RetryAfter)
			require.Equal(t, 1, calls)
			if !tc.wantWarn {
				require.Zero(t, logs.Len())
				return
			}

			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			require.Equal(t, zap.WarnLevel, entry.Level)
			require.Equal(t, "invalid accrual Retry-After header; using fallback", entry.Message)
			fields := entry.ContextMap()
			require.Equal(t, tc.header, fields["retry_after"])
			require.Equal(t, 20*time.Second, fields["fallback"])
		})
	}
}

func TestClientCancellationAndTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().
			Done()
	}))
	defer server.Close()

	client := accrual.NewClient(server.URL, &http.Client{Timeout: 20 * time.Millisecond}, oneAttempt(t), zap.NewNop())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.Fetch(ctx, "18")
	require.ErrorIs(t, err, context.Canceled)
	_, err = client.Fetch(context.Background(), "18")
	require.ErrorIs(t, err, model.ErrAccrualUnavailable)
	require.True(t, errors.Is(err, context.DeadlineExceeded))
	require.False(t, errors.Is(err, model.ErrAccrualServerError))
	server.Close()
	_, err = client.Fetch(context.Background(), "18")
	require.ErrorIs(t, err, model.ErrAccrualUnavailable)
	require.False(t, errors.Is(err, model.ErrAccrualServerError))
}

type trackedBody struct {
	io.Reader
	closed   bool
	closeErr error
}

func (b *trackedBody) Close() error {
	b.closed = true
	return b.closeErr
}

func TestClientClosesBody(t *testing.T) {
	for name, tc := range map[string]struct {
		code     int
		body     string
		closeErr error
	}{
		"success": {
			code: 200,
			body: `{"order":"18","status":"PROCESSED"}`,
		},
		"invalid response": {
			code: 200,
			body: "{",
		},
		"not registered": {
			code: 204,
		},
		"limited": {
			code: 429,
		},
		"unavailable": {
			code: 500,
		},
		"close fails": {
			code:     200,
			body:     `{"order":"18","status":"PROCESSED"}`,
			closeErr: errors.New("close failed"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := &trackedBody{Reader: strings.NewReader(tc.body), closeErr: tc.closeErr}
			doer := NewMockHTTPDoer(gomock.NewController(t))
			doer.EXPECT().Do(gomock.Any()).
				Return(&http.Response{StatusCode: tc.code, Body: body, Header: make(http.Header)}, nil)
			got, err := accrual.NewClient("http://accrual.test", doer, oneAttempt(t), zap.NewNop()).
				Fetch(context.Background(), "18")
			require.True(t, body.closed)
			if tc.closeErr != nil {
				require.ErrorIs(t, err, tc.closeErr)
				require.False(t, errors.Is(err, model.ErrAccrualServerError))
				require.Zero(t, got)
			}
		})
	}
}

func oneAttempt(t *testing.T) *retry.Retryer {
	t.Helper()
	policy, err := strategy.NewExponential(1, 0, time.Second, checke.NewSQLState(nil))
	require.NoError(t, err)

	return retry.NewRetryer(policy)
}

func TestClientRetriesRateLimitAndClosesEachAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := NewMockHTTPDoer(gomock.NewController(t))
		first := &trackedBody{Reader: strings.NewReader("")}
		second := &trackedBody{Reader: strings.NewReader("")}
		final := &trackedBody{Reader: strings.NewReader(`{"order":"18","status":"PROCESSED","accrual":12.345}`)}
		started := time.Now()
		var previous *http.Request
		calls := 0
		doer.EXPECT().Do(gomock.Any()).Times(3).
			DoAndReturn(func(request *http.Request) (*http.Response, error) {
				require.NotSame(t, previous, request, "each attempt creates its own request")
				require.Equal(t, "/api/orders/18", request.URL.Path)
				require.Empty(t, request.Header.Get("Authorization"))
				previous = request
				calls++

				switch calls {
				case 1:
					return &http.Response{
						StatusCode: 429,
						Header:     http.Header{"Retry-After": []string{"60"}},
						Body:       first,
					}, nil
				case 2:
					require.True(t, first.closed)
					require.Equal(t, time.Minute, time.Since(started))
					return &http.Response{
						StatusCode: 429,
						Header:     http.Header{"Retry-After": []string{"20"}},
						Body:       second,
					}, nil
				default:
					require.True(t, second.closed)
					require.Equal(t, 80*time.Second, time.Since(started))
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: final}, nil
				}
			})
		client := accrual.NewClient("http://accrual.test", doer, retry.NewRetryer(strategy.NewRateLimit()), zap.NewNop())
		result, err := client.Fetch(context.Background(), "18")
		require.NoError(t, err)
		require.Equal(t, int64(1235), result.Accrual)
		require.True(t, final.closed)
	})
}

func TestClientRateLimitCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := NewMockHTTPDoer(gomock.NewController(t))
		body := &trackedBody{Reader: strings.NewReader("")}
		doer.EXPECT().Do(gomock.Any()).
			Return(
				&http.Response{
					StatusCode: 429,
					Header:     http.Header{"Retry-After": []string{"60"}},
					Body:       body,
				},
				nil,
			)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		client := accrual.NewClient("http://accrual.test", doer, retry.NewRetryer(strategy.NewRateLimit()), zap.NewNop())
		done := make(chan error, 1)
		go func() {
			result, err := client.Fetch(ctx, "18")
			require.Zero(t, result)
			done <- err
		}()
		synctest.Wait()
		require.True(t, body.closed, "body must close before the retry wait")
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestClientStopsOnUnmatchedResponseAfterRateLimit(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}

		w.WriteHeader(500)
	}))
	defer server.Close()

	client := accrual.NewClient(server.URL, server.Client(), retry.NewRetryer(strategy.NewRateLimit()), zap.NewNop())
	result, err := client.Fetch(context.Background(), "18")
	require.ErrorIs(t, err, model.ErrAccrualUnavailable)
	require.Zero(t, result)
	require.Equal(t, 2, calls)
}

type compositeStep struct {
	status      int
	retryAfter  string
	body        string
	delayBefore time.Duration
	doErr       error
	closeErr    error
}

func compositeRetryer(t *testing.T) *retry.Retryer {
	t.Helper()
	serverErrors, err := strategy.NewExponential(
		3,
		200*time.Millisecond,
		time.Second,
		checke.NewAccrualServerError(),
	)
	require.NoError(t, err)

	return retry.NewRetryer(strategy.NewComposite(strategy.NewRateLimit(), serverErrors))
}

func TestClientCompositeRetries(t *testing.T) {
	closeFailure := errors.New("close failed")
	networkFailure := errors.New("network failed")
	processed := model.AccrualResult{
		Number:  "18",
		Status:  model.AccrualProcessed,
		Accrual: 1235,
	}

	for name, tc := range map[string]struct {
		steps       []compositeStep
		want        model.AccrualResult
		wantErr     error
		cause       error
		serverError bool
	}{
		"server errors then success": {
			steps: []compositeStep{
				{status: 500},
				{status: 599, delayBefore: 200 * time.Millisecond},
				{status: 200, body: `{"order":"18","status":"PROCESSED","accrual":12.345}`, delayBefore: 600 * time.Millisecond},
			},
			want: processed,
		},
		"server errors exhausted": {
			steps: []compositeStep{
				{status: 500},
				{status: 500, delayBefore: 200 * time.Millisecond},
				{status: 500, delayBefore: 600 * time.Millisecond},
			},
			wantErr:     model.ErrAccrualUnavailable,
			serverError: true,
		},
		"rate limit then server error": {
			steps: []compositeStep{
				{status: 429, retryAfter: "20"},
				{status: 500, delayBefore: 20 * time.Second},
				{status: 200, body: `{"order":"18","status":"PROCESSED","accrual":12.345}`, delayBefore: 20*time.Second + 400*time.Millisecond},
			},
			want: processed,
		},
		"rate limits consume server attempt budget": {
			steps: []compositeStep{
				{status: 429, retryAfter: "0"},
				{status: 429, retryAfter: "0"},
				{status: 500},
			},
			wantErr:     model.ErrAccrualUnavailable,
			serverError: true,
		},
		"rate limits exceed server attempt budget": {
			steps: []compositeStep{
				{status: 429, retryAfter: "0"},
				{status: 429, retryAfter: "0"},
				{status: 429, retryAfter: "0"},
				{status: 429, retryAfter: "0"},
				{status: 200, body: `{"order":"18","status":"PROCESSED","accrual":12.345}`},
			},
			want: processed,
		},
		"not registered does not retry": {
			steps:   []compositeStep{{status: 204}},
			wantErr: model.ErrAccrualNotRegistered,
		},
		"unexpected status does not retry": {
			steps:   []compositeStep{{status: 403}},
			wantErr: model.ErrAccrualUnavailable,
		},
		"invalid response does not retry": {
			steps:   []compositeStep{{status: 200, body: "{"}},
			wantErr: model.ErrAccrualInvalidResponse,
		},
		"network error does not retry": {
			steps:   []compositeStep{{doErr: networkFailure}},
			wantErr: model.ErrAccrualUnavailable,
			cause:   networkFailure,
		},
		"request timeout does not retry": {
			steps:   []compositeStep{{doErr: context.DeadlineExceeded}},
			wantErr: model.ErrAccrualUnavailable,
			cause:   context.DeadlineExceeded,
		},
		"close error does not retry": {
			steps: []compositeStep{{
				status:   200,
				body:     `{"order":"18","status":"PROCESSED","accrual":12.345}`,
				closeErr: closeFailure,
			}},
			wantErr: model.ErrAccrualUnavailable,
			cause:   closeFailure,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				doer := NewMockHTTPDoer(gomock.NewController(t))
				started := time.Now()
				calls := 0
				var previousRequest *http.Request
				var previousBody *trackedBody

				doer.EXPECT().Do(gomock.Any()).Times(len(tc.steps)).
					DoAndReturn(func(request *http.Request) (*http.Response, error) {
						step := tc.steps[calls]
						calls++
						require.Equal(t, step.delayBefore, time.Since(started))
						if previousRequest != nil {
							require.NotSame(t, previousRequest, request)
							require.True(t, previousBody.closed)
						}
						previousRequest = request
						previousBody = nil

						if step.doErr != nil {
							return nil, step.doErr
						}

						body := &trackedBody{Reader: strings.NewReader(step.body), closeErr: step.closeErr}
						previousBody = body
						header := make(http.Header)
						if step.retryAfter != "" {
							header.Set("Retry-After", step.retryAfter)
						}

						return &http.Response{StatusCode: step.status, Header: header, Body: body}, nil
					})

				client := accrual.NewClient("http://accrual.test", doer, compositeRetryer(t), zap.NewNop())
				result, err := client.Fetch(context.Background(), "18")
				require.Equal(t, len(tc.steps), calls)
				if previousBody != nil {
					require.True(t, previousBody.closed)
				}
				require.Equal(t, tc.serverError, errors.Is(err, model.ErrAccrualServerError))
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
					require.Zero(t, result)
					if tc.cause != nil {
						require.ErrorIs(t, err, tc.cause)
					}
					return
				}

				require.NoError(t, err)
				require.Equal(t, tc.want, result)
			})
		})
	}
}

func TestClientCompositeCancellationDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := NewMockHTTPDoer(gomock.NewController(t))
		body := &trackedBody{Reader: strings.NewReader("")}
		doer.EXPECT().Do(gomock.Any()).Return(
			&http.Response{
				StatusCode: 500,
				Header:     make(http.Header),
				Body:       body,
			},
			nil,
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		client := accrual.NewClient("http://accrual.test", doer, compositeRetryer(t), zap.NewNop())
		done := make(chan error, 1)
		go func() {
			result, err := client.Fetch(ctx, "18")
			require.Zero(t, result)
			done <- err
		}()

		synctest.Wait()
		require.True(t, body.closed)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

type httpDoerFunc func(*http.Request) (*http.Response, error)

func (f httpDoerFunc) Do(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestClientRateLimitPausesConcurrentFetches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		firstStarted := make(chan struct{})
		secondStarted := make(chan struct{})
		var mu sync.Mutex
		var attemptTimes []time.Duration
		attempts := make(map[string]int)
		started := time.Now()

		doer := httpDoerFunc(func(request *http.Request) (*http.Response, error) {
			number := strings.TrimPrefix(request.URL.Path, "/api/orders/")
			mu.Lock()
			attemptTimes = append(attemptTimes, time.Since(started))
			attempts[number]++
			attempt := attempts[number]
			mu.Unlock()

			if number == "18" && attempt == 1 {
				close(firstStarted)
				<-secondStarted
				return &http.Response{
					StatusCode: 429,
					Header:     http.Header{"Retry-After": []string{"60"}},
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			if number == "26" {
				select {
				case <-secondStarted:
				default:
					close(secondStarted)
					return &http.Response{
						StatusCode: 500,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}
			}

			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(
					fmt.Sprintf(`{"order":%q,"status":"PROCESSED"}`, number),
				)),
			}, nil
		})

		client := accrual.NewClient("http://accrual.test", doer, compositeRetryer(t), zap.NewNop())
		firstDone := make(chan error, 1)
		secondDone := make(chan error, 1)
		go func() {
			_, err := client.Fetch(context.Background(), "18")
			firstDone <- err
		}()
		<-firstStarted
		go func() {
			_, err := client.Fetch(context.Background(), "26")
			secondDone <- err
		}()
		synctest.Wait()

		mu.Lock()
		require.Equal(t, []time.Duration{0, 0}, attemptTimes)
		mu.Unlock()

		time.Sleep(59 * time.Second)
		mu.Lock()
		require.Equal(t, []time.Duration{0, 0}, attemptTimes)
		mu.Unlock()

		time.Sleep(time.Second)
		require.NoError(t, <-firstDone)
		require.NoError(t, <-secondDone)
		mu.Lock()
		require.Equal(t, []time.Duration{0, 0, time.Minute, time.Minute}, attemptTimes)
		mu.Unlock()
	})
}
