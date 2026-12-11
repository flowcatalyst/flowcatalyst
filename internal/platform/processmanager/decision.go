package processmanager

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DecisionProtocolVersion is the wire contract version for DecisionRequest/DecisionResponse.
const DecisionProtocolVersion = 1

// DecisionOutcome classifies a handler's decision.
type DecisionOutcome string

const (
	OutcomeTransition DecisionOutcome = "TRANSITION"
	OutcomeNoOp       DecisionOutcome = "NO_OP"
	OutcomeDefer      DecisionOutcome = "DEFER"
	OutcomeFail       DecisionOutcome = "FAIL"
)

// DecisionRequest is sent to a JVM Function or Remote HTTP Process Manager handler.
type DecisionRequest struct {
	ProtocolVersion int                 `json:"protocolVersion"`
	ProcessCode     string              `json:"processCode"`
	ProcessVersion  int                 `json:"processVersion"`
	ScenarioCode    string              `json:"scenarioCode,omitempty"`
	Instance        DecisionInstanceRef `json:"instance"`
	Trigger         DecisionTriggerRef  `json:"trigger"`
}

// DecisionInstanceRef is the instance state snapshot passed to a stateless handler.
type DecisionInstanceRef struct {
	ID            string            `json:"id"`
	ClientID      string            `json:"clientId"`
	ClientCode    string            `json:"clientCode,omitempty"`
	IsNew         bool              `json:"isNew"`
	State         string            `json:"state"`
	Version       int               `json:"version"`
	CorrelationID string            `json:"correlationId"`
	Keys          map[string]string `json:"keys"`
	Flags         []string          `json:"flags"`
	Data          json.RawMessage   `json:"data,omitempty"`
	CreatedAt     time.Time         `json:"createdAt"`
}

// DecisionTriggerRef describes the incoming event or timeout that triggered evaluation.
type DecisionTriggerRef struct {
	Kind         TriggerKind     `json:"kind"`
	EventID      string          `json:"eventId,omitempty"`
	EventType    string          `json:"eventType,omitempty"`
	OccurredAt   time.Time       `json:"occurredAt"`
	TimeoutLabel string          `json:"timeoutLabel,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
}

// DecisionResponse is returned by a JVM Function or Remote HTTP Process Manager handler.
type DecisionResponse struct {
	Outcome      DecisionOutcome     `json:"outcome"`
	NextState    string              `json:"nextState,omitempty"`
	Data         json.RawMessage     `json:"data,omitempty"`
	BindKeys     map[string]string   `json:"bindKeys,omitempty"`
	SetFlags     []string            `json:"setFlags,omitempty"`
	Attributes   map[string]string   `json:"attributes,omitempty"`
	DispatchJobs []DecisionJobOutput `json:"dispatchJobs,omitempty"`
	Events       []DecisionEventOut  `json:"events,omitempty"`
	Timeout      *DecisionTimeout    `json:"timeout,omitempty"`
	DelaySeconds int                 `json:"delaySeconds,omitempty"`
	Reason       string              `json:"reason,omitempty"`
	ErrorCode    string              `json:"errorCode,omitempty"`
	Message      string              `json:"message,omitempty"`
}

// DecisionJobOutput is one DispatchJob requested by the handler.
type DecisionJobOutput struct {
	Code                 string          `json:"code"`
	MessageGroup         string          `json:"messageGroup,omitempty"`
	IdempotencyKeySuffix string          `json:"idempotencyKeySuffix,omitempty"`
	ScheduledFor         *time.Time      `json:"scheduledFor,omitempty"`
	Payload              json.RawMessage `json:"payload,omitempty"`
}

// DecisionEventOut is one domain event requested by the handler.
type DecisionEventOut struct {
	EventType string          `json:"eventType"`
	Subject   string          `json:"subject,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// DecisionTimeout optionally overrides/sets a state timeout from a handler decision.
type DecisionTimeout struct {
	After string `json:"after"`
	Label string `json:"label,omitempty"`
}

// ValidateDecision enforces that a handler's returned DecisionResponse conforms strictly
// to the declared Graph and TriggerSpec.
func ValidateDecision(g Graph, tr TriggerSpec, currentState string, resp DecisionResponse) error {
	switch resp.Outcome {
	case OutcomeNoOp:
		return nil
	case OutcomeDefer:
		if resp.DelaySeconds < 0 {
			return errors.New("defer delaySeconds must be >= 0")
		}
		return nil
	case OutcomeFail:
		if strings.TrimSpace(resp.ErrorCode) == "" {
			return errors.New("fail decision requires errorCode")
		}
		return nil
	case OutcomeTransition:
		if resp.NextState == "" {
			return errors.New("transition decision requires nextState")
		}
		if _, ok := g.States[resp.NextState]; !ok {
			return fmt.Errorf("nextState %q does not exist in graph", resp.NextState)
		}
		if len(tr.AllowedNextStates) > 0 && resp.NextState != currentState && !slices.Contains(tr.AllowedNextStates, resp.NextState) {
			return fmt.Errorf("nextState %q is not in trigger allowedNextStates %v", resp.NextState, tr.AllowedNextStates)
		}
		for k, v := range resp.BindKeys {
			if !keyNamePat.MatchString(k) || strings.TrimSpace(v) == "" {
				return fmt.Errorf("invalid bindKey %q=%q", k, v)
			}
		}
		for _, job := range resp.DispatchJobs {
			if strings.TrimSpace(job.Code) == "" {
				return errors.New("dispatch job code is required")
			}
			if len(tr.EmitsDispatchCodes) > 0 && !slices.Contains(tr.EmitsDispatchCodes, job.Code) {
				return fmt.Errorf("dispatch job code %q not declared in trigger emitsDispatchCodes %v", job.Code, tr.EmitsDispatchCodes)
			}
			if len(g.DispatchTargets) > 0 {
				if _, ok := g.DispatchTargetFor(job.Code); !ok {
					return fmt.Errorf("dispatch job code %q not declared in graph dispatchTargets", job.Code)
				}
			}
		}
		if resp.Timeout != nil {
			d, err := time.ParseDuration(resp.Timeout.After)
			if err != nil || d <= 0 || d > MaxAllowedTimeout {
				return fmt.Errorf("invalid decision timeout.after %q", resp.Timeout.After)
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown decision outcome %q", resp.Outcome)
	}
}

// DecisionExecutor invokes a Function or Remote HTTP Process Manager handler.
type DecisionExecutor interface {
	Execute(ctx context.Context, mgr Manager, ver Version, req DecisionRequest) (DecisionResponse, error)
}

// TargetResolver resolves the HTTP delivery URL and signing secret for a Manager/Version.
type TargetResolver interface {
	ResolveTarget(ctx context.Context, mgr Manager, ver Version) (url string, signingSecret string, err error)
}

// HTTPDecisionExecutor calls a Function runner or Remote HTTP service over signed POST JSON.
type HTTPDecisionExecutor struct {
	Client   *http.Client
	Resolver TargetResolver
	Now      func() time.Time
}

func (e *HTTPDecisionExecutor) Execute(ctx context.Context, mgr Manager, ver Version, req DecisionRequest) (DecisionResponse, error) {
	var zero DecisionResponse
	if e.Resolver == nil {
		return zero, errors.New("processmanager: no TargetResolver configured for HTTPDecisionExecutor")
	}
	targetURL, secret, err := e.Resolver.ResolveTarget(ctx, mgr, ver)
	if err != nil {
		return zero, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return zero, fmt.Errorf("marshal decision request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return zero, fmt.Errorf("build decision request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if secret != "" {
		nowFn := e.Now
		if nowFn == nil {
			nowFn = time.Now
		}
		ts := strconv.FormatInt(nowFn().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts))
		mac.Write([]byte("."))
		mac.Write(body)
		httpReq.Header.Set("X-FlowCatalyst-Timestamp", ts)
		httpReq.Header.Set("X-FlowCatalyst-Signature", hex.EncodeToString(mac.Sum(nil)))
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	httpResp, err := client.Do(httpReq)
	if err != nil {
		return zero, fmt.Errorf("call process manager handler %s: %w", mgr.Code, err)
	}
	defer httpResp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
	if err != nil {
		return zero, fmt.Errorf("read decision response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return zero, fmt.Errorf("process manager handler %s answered HTTP %d: %s", mgr.Code, httpResp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	dec := json.NewDecoder(bytes.NewReader(respBytes))
	dec.DisallowUnknownFields()
	var out DecisionResponse
	if err := dec.Decode(&out); err != nil {
		return zero, fmt.Errorf("decode decision response from %s: %w", mgr.Code, err)
	}
	return out, nil
}
