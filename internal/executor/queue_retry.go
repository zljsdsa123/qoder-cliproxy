package executor

import (
	"errors"
	"math/rand"
	"net/http"
	"time"

	"github.com/zljsdsa123/qoder-cliproxy/internal/qoder"
	"github.com/zljsdsa123/qoder-cliproxy/internal/quota"
)

const (
	queueRetryMaxRounds = 6
	queueRetryMaxWait   = 10 * time.Minute
	queueRetryMaxJitter = 2 * time.Second
)

type inferenceOpener func() (*http.Response, error)

type queueRetryState struct {
	rounds int
	waited time.Duration
}

type queueRetryRuntime struct {
	sleep  func(time.Duration)
	jitter func() time.Duration
}

func defaultQueueRetryRuntime() queueRetryRuntime {
	return queueRetryRuntime{
		sleep: time.Sleep,
		jitter: func() time.Duration {
			return time.Duration(rand.Int63n(int64(queueRetryMaxJitter) + 1))
		},
	}
}

func (s *queueRetryState) wait(err error, runtime queueRetryRuntime) bool {
	var business *streamBusinessError
	if !errors.As(err, &business) || business.Code != "10605" || business.RetryAfterSeconds <= 0 || s.rounds >= queueRetryMaxRounds {
		return false
	}
	delay := time.Duration(business.RetryAfterSeconds)*time.Second + runtime.jitter()
	if delay <= 0 || s.waited+delay > queueRetryMaxWait {
		return false
	}
	runtime.sleep(delay)
	s.rounds++
	s.waited += delay
	return true
}

// openInferenceWithQueueRetry retries queue errors returned as ordinary HTTP
// responses before exposing an error to the host.
func openInferenceWithQueueRetry(open inferenceOpener, state *queueRetryState, runtime queueRetryRuntime, cred *qoder.Credential, authID string) (*http.Response, error) {
	for {
		resp, err := open()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < http.StatusBadRequest {
			return resp, nil
		}
		body := qoder.ErrorBody(resp)
		_ = resp.Body.Close()
		if business := decodeBusinessError([]byte(body)); business != nil {
			if state.wait(business, runtime) {
				continue
			}
			if business.Code == "10605" {
				return nil, quota.ClassifyStream(cred, authID, business.Code, business.Message)
			}
		}
		return nil, quota.Classify(resp.StatusCode, body, cred, authID)
	}
}

// scanWithQueueRetry retries an in-stream 10605 only before the caller has
// committed output to the downstream stream. Buffered callers can discard the
// current attempt; async host-stream callers pass a committed predicate.
func scanWithQueueRetry(resp *http.Response, open inferenceOpener, state *queueRetryState, runtime queueRetryRuntime, emit func([]byte) error, committed func() bool, reset func(), cred *qoder.Credential, authID string) (*foldedMessage, error) {
	for {
		folded, err := scanStream(resp.Body, emit)
		_ = resp.Body.Close()
		if err == nil {
			return folded, nil
		}
		if committed == nil || !committed() {
			if state.wait(err, runtime) {
				if reset != nil {
					reset()
				}
				resp, err = openInferenceWithQueueRetry(open, state, runtime, cred, authID)
				if err == nil {
					continue
				}
				return nil, err
			}
		}
		return nil, err
	}
}
