package api

import (
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
)

// The provider callback routes (docs/mail-spec.md section 8): public, authenticated by the
// provider's signature, refused 401 before anything is applied when it does not verify.
const (
	SendGridEventsPath  = "/api/mail/providers/sendgrid/events"
	SESNotificationPath = "/api/mail/providers/ses/notifications"
	// maxCallbackBody bounds a callback's body (SendGrid batches events; SNS messages are at most
	// 256 KiB).
	maxCallbackBody = 4 << 20
)

// MountCallbacks mounts the provider callback routes on r, outside the bearer-token middleware.
// A provider whose verification is not configured answers 404.
func MountCallbacks(r chi.Router, s *State, mw ...func(http.Handler) http.Handler) {
	r.With(mw...).Post(SendGridEventsPath, s.sendGridEvents)
	r.With(mw...).Post(SESNotificationPath, s.sesNotification)
}

func (s *State) sendGridEvents(w http.ResponseWriter, r *http.Request) {
	if s.SendGridWebhook == nil || s.Callbacks == nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	if err := s.SendGridWebhook.Verify(r.Header.Get("X-Twilio-Email-Event-Webhook-Timestamp"),
		r.Header.Get("X-Twilio-Email-Event-Webhook-Signature"), body); err != nil {
		mail.Callbacks.WithLabelValues("sendgrid", "invalid_signature").Inc()
		http.Error(w, "signature does not verify", http.StatusUnauthorized)
		return
	}
	callbacks, ignored, err := provider.ParseSendGridEvents(body)
	if err != nil {
		mail.Callbacks.WithLabelValues("sendgrid", "invalid").Inc()
		http.Error(w, "unreadable events", http.StatusBadRequest)
		return
	}
	mail.Callbacks.WithLabelValues("sendgrid", mail.CallbackIgnored).Add(float64(ignored))
	s.apply(w, r, "sendgrid", callbacks)
}

func (s *State) sesNotification(w http.ResponseWriter, r *http.Request) {
	if s.SNS == nil || s.Callbacks == nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	m, err := s.SNS.Verify(r.Context(), body)
	if err != nil {
		mail.Callbacks.WithLabelValues("ses", "invalid_signature").Inc()
		http.Error(w, "signature does not verify", http.StatusUnauthorized)
		return
	}
	switch m.Type {
	case "SubscriptionConfirmation":
		if err := s.SNS.Confirm(r.Context(), m); err != nil {
			slog.WarnContext(r.Context(), "mail: SNS subscription not confirmed", "topic", m.TopicArn, "err", err)
			http.Error(w, "confirmation failed", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	case "Notification":
	default:
		w.WriteHeader(http.StatusOK)
		return
	}
	callbacks, ignored, err := provider.ParseSESEvent(m.Message)
	if err != nil {
		mail.Callbacks.WithLabelValues("ses", "invalid").Inc()
		w.WriteHeader(http.StatusOK) // verified but unreadable: SNS would only send it again
		return
	}
	if ignored {
		mail.Callbacks.WithLabelValues("ses", mail.CallbackIgnored).Inc()
	}
	s.apply(w, r, "ses", callbacks)
}

// apply records each callback; a database failure answers 500 so the provider sends it again (a
// callback applied twice writes one outcome).
func (s *State) apply(w http.ResponseWriter, r *http.Request, name string, callbacks []provider.Callback) {
	for _, cb := range callbacks {
		cb.Provider = name
		result, err := s.Callbacks.ApplyCallback(r.Context(), cb)
		if err != nil {
			slog.ErrorContext(r.Context(), "mail: callback not recorded", "provider", name, "err", err)
			http.Error(w, "not recorded", http.StatusInternalServerError)
			return
		}
		mail.Callbacks.WithLabelValues(name, result).Inc()
	}
	w.WriteHeader(http.StatusOK)
}
