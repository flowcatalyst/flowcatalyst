package api

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
)

// The console's Mail pages (internal/ui/pages/mail.go) read and write through the routes' own
// handlers, so a page and the API check and record the same way.

// DeliverySearch is the delivery search's filter.
type DeliverySearch = searchDeliveriesInput

// Types lists the types (of an application, "" for all).
func (s *State) Types(ctx context.Context, applicationCode string) ([]MailTypeResponse, error) {
	out, err := s.listTypes(ctx, &listTypesInput{ApplicationCode: applicationCode})
	if err != nil {
		return nil, err
	}
	return out.Body.Types, nil
}

// SetTypeSettings sets a type's essential mark and repeat window.
func (s *State) SetTypeSettings(ctx context.Context, typeID string, body MailTypeSettingsRequest) error {
	_, err := s.setTypeSettings(ctx, &typeSettingsInput{ID: typeID, Body: body})
	return err
}

// Limits lists the limits (filters optional).
func (s *State) Limits(ctx context.Context, applicationCode, clientID string) ([]MailLimitResponse, error) {
	out, err := s.listLimits(ctx, &listLimitsInput{ApplicationCode: applicationCode, ClientID: clientID})
	if err != nil {
		return nil, err
	}
	return out.Body.Limits, nil
}

// SetLimit sets a limit.
func (s *State) SetLimit(ctx context.Context, req SetMailLimitRequest) error {
	_, err := s.setLimit(ctx, &apicommon.In[SetMailLimitRequest]{Body: req})
	return err
}

// RemoveLimit removes a limit.
func (s *State) RemoveLimit(ctx context.Context, id string) error {
	_, err := s.removeLimit(ctx, &idInput{ID: id})
	return err
}

// Pauses lists the pauses.
func (s *State) Pauses(ctx context.Context) ([]MailPauseResponse, error) {
	out, err := s.listPauses(ctx, &listPausesInput{})
	if err != nil {
		return nil, err
	}
	return out.Body.Pauses, nil
}

// Pause pauses a scope.
func (s *State) Pause(ctx context.Context, req PauseMailRequest) error {
	_, err := s.pause(ctx, &apicommon.In[PauseMailRequest]{Body: req})
	return err
}

// Resume removes a pause.
func (s *State) Resume(ctx context.Context, id string) error {
	_, err := s.resume(ctx, &idInput{ID: id})
	return err
}

// Suppressions searches the suppression list.
func (s *State) Suppressions(ctx context.Context, clientID, address string) ([]MailSuppressionResponse, error) {
	out, err := s.listSuppressions(ctx, &listSuppressionsInput{ClientID: clientID, Address: address})
	if err != nil {
		return nil, err
	}
	return out.Body.Suppressions, nil
}

// RemoveSuppression removes an entry.
func (s *State) RemoveSuppression(ctx context.Context, id string) error {
	_, err := s.removeSuppression(ctx, &idInput{ID: id})
	return err
}

// Domains lists the domains.
func (s *State) Domains(ctx context.Context) ([]MailDomainResponse, error) {
	out, err := s.listDomains(ctx, &listDomainsInput{})
	if err != nil {
		return nil, err
	}
	return out.Body.Domains, nil
}

// CreateDomain adds a domain.
func (s *State) CreateDomain(ctx context.Context, req CreateMailDomainRequest) error {
	_, err := s.createDomain(ctx, &apicommon.In[CreateMailDomainRequest]{Body: req})
	return err
}

// CheckDomain checks a domain now.
func (s *State) CheckDomain(ctx context.Context, id string) error {
	_, err := s.checkDomain(ctx, &idInput{ID: id})
	return err
}

// RemoveDomain removes a domain.
func (s *State) RemoveDomain(ctx context.Context, id string) error {
	_, err := s.removeDomain(ctx, &idInput{ID: id})
	return err
}

// Senders lists the senders.
func (s *State) Senders(ctx context.Context) ([]MailSenderResponse, error) {
	out, err := s.listSenders(ctx, &listSendersInput{})
	if err != nil {
		return nil, err
	}
	return out.Body.Senders, nil
}

// SetSender sets a sender.
func (s *State) SetSender(ctx context.Context, req SetMailSenderRequest) error {
	_, err := s.setSender(ctx, &apicommon.In[SetMailSenderRequest]{Body: req})
	return err
}

// RemoveSender removes a sender.
func (s *State) RemoveSender(ctx context.Context, id string) error {
	_, err := s.removeSender(ctx, &idInput{ID: id})
	return err
}

// Deliveries searches the deliveries (anchor, platform:admin:mail:view).
func (s *State) Deliveries(ctx context.Context, f DeliverySearch) ([]MailDeliveryResponse, error) {
	out, err := s.searchDeliveries(ctx, &f)
	if err != nil {
		return nil, err
	}
	return out.Body.Deliveries, nil
}
