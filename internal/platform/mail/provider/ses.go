package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/smithy-go"
)

// SESAPI is the part of *sesv2.Client the SES provider calls.
type SESAPI interface {
	SendEmail(ctx context.Context, in *sesv2.SendEmailInput, optFns ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error)
	CreateEmailIdentity(ctx context.Context, in *sesv2.CreateEmailIdentityInput, optFns ...func(*sesv2.Options)) (*sesv2.CreateEmailIdentityOutput, error)
	GetEmailIdentity(ctx context.Context, in *sesv2.GetEmailIdentityInput, optFns ...func(*sesv2.Options)) (*sesv2.GetEmailIdentityOutput, error)
}

var _ SESAPI = (*sesv2.Client)(nil)

// SESConfig configures the SES provider.
type SESConfig struct {
	Region           string // required unless Client is given
	ConfigurationSet string // optional: its event destination is the SNS topic of the callbacks
	// Client is the SES v2 API. nil: a client built from the default AWS
	// configuration chain in Region (the role's credentials; never a static key).
	Client SESAPI
}

// SES sends through Amazon SES v2 with the platform's raw MIME
// (docs/mail-spec.md 6.3).
type SES struct {
	client    SESAPI
	configSet string
}

// NewSES builds the SES provider. Building the default client reads the AWS
// configuration chain but calls no AWS API.
func NewSES(ctx context.Context, cfg SESConfig) (*SES, error) {
	client := cfg.Client
	if client == nil {
		if cfg.Region == "" {
			return nil, errors.New("ses: no region")
		}
		awsCfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(cfg.Region))
		if err != nil {
			return nil, fmt.Errorf("ses: loading the AWS configuration: %w", err)
		}
		client = sesv2.NewFromConfig(awsCfg)
	}
	return &SES{client: client, configSet: cfg.ConfigurationSet}, nil
}

// Name is "ses".
func (s *SES) Name() string { return "ses" }

// Send sends the copy's MIME to its one recipient, tagged with the delivery
// and message ids.
func (s *SES) Send(ctx context.Context, m Message) (Sent, error) {
	if m.Recipient == "" {
		return Sent{}, sendErr(Unusable, "SES_INVALID_MESSAGE", errors.New("ses: the copy has no recipient"))
	}
	raw, err := BuildMIME(m)
	if err != nil {
		return Sent{}, sendErr(Unusable, "MAIL_MIME_INVALID", err)
	}
	in := &sesv2.SendEmailInput{
		Content:          &types.EmailContent{Raw: &types.RawMessage{Data: raw}},
		Destination:      &types.Destination{ToAddresses: []string{m.Recipient}},
		FromEmailAddress: aws.String(m.From.Address),
	}
	if s.configSet != "" {
		in.ConfigurationSetName = aws.String(s.configSet)
	}
	for _, t := range []struct{ name, value string }{{"fc_delivery_id", m.DeliveryID}, {"fc_message_id", m.MessageID}} {
		if v := sesTagValue(t.value); v != "" {
			in.EmailTags = append(in.EmailTags, types.MessageTag{Name: aws.String(t.name), Value: aws.String(v)})
		}
	}
	out, err := s.client.SendEmail(ctx, in)
	if err != nil {
		return Sent{}, sesSendError(err, m.From.Address)
	}
	return Sent{ProviderMessageID: aws.ToString(out.MessageId)}, nil
}

// sesTagValue keeps what SES allows in a tag value (ASCII letters, digits,
// '_' and '-', at most 256 characters); anything else becomes '_'.
func sesTagValue(v string) string {
	b := []byte(v)
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			b[i] = '_'
		}
	}
	if len(b) > 256 {
		b = b[:256]
	}
	return string(b)
}

// sesSendError classifies a SendEmail failure. The error text keeps the API
// error's code only: SES messages can quote addresses.
func sesSendError(err error, from string) *SendError {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		var netErr net.Error
		if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return sendErr(Transient, "SES_TRANSPORT", err)
		}
		var respErr *awshttp.ResponseError
		if errors.As(err, &respErr) && respErr.HTTPStatusCode() >= 500 {
			return sendErr(Transient, "SES_SERVER_ERROR", fmt.Errorf("ses: status %d", respErr.HTTPStatusCode()))
		}
		// No API error: credentials not found, a signing failure, a transport
		// failure the SDK wrapped. None of it names a recipient.
		return sendErr(Transient, "SES_TRANSPORT", err)
	}
	code := apiErr.ErrorCode()
	cause := fmt.Errorf("ses: %s", code)
	switch {
	case code == "MessageRejected":
		// A rejection that names the sender (its identity not verified) is
		// this provider's problem, not the recipient's.
		if from != "" && strings.Contains(strings.ToLower(apiErr.ErrorMessage()), strings.ToLower(from)) {
			return sendErr(Unusable, "SES_SENDER_REJECTED", cause)
		}
		return sendErr(Refused, "SES_MESSAGE_REJECTED", cause)
	case code == "MailFromDomainNotVerifiedException" || code == "MailFromDomainNotVerified":
		return sendErr(Unusable, "SES_MAIL_FROM_NOT_VERIFIED", cause)
	case code == "AccountSuspendedException":
		return sendErr(Unusable, "SES_ACCOUNT_SUSPENDED", cause)
	case code == "SendingPausedException" || code == "AccountSendingPausedException":
		return sendErr(Unusable, "SES_SENDING_PAUSED", cause)
	case strings.HasPrefix(code, "AccessDenied"), code == "UnrecognizedClientException",
		code == "InvalidClientTokenId", code == "SignatureDoesNotMatch", code == "MissingAuthenticationToken":
		return sendErr(Unusable, "SES_ACCESS_DENIED", cause)
	case code == "NotFoundException":
		return sendErr(Unusable, "SES_IDENTITY_NOT_FOUND", cause)
	case code == "BadRequestException":
		return sendErr(Unusable, "SES_BAD_REQUEST", cause)
	case code == "TooManyRequestsException", code == "LimitExceededException", strings.HasPrefix(code, "Throttl"):
		return sendErr(Transient, "SES_THROTTLED", cause)
	case apiErr.ErrorFault() == smithy.FaultServer, code == "InternalServiceErrorException":
		return sendErr(Transient, "SES_SERVER_ERROR", cause)
	case apiErr.ErrorFault() == smithy.FaultClient:
		return sendErr(Unusable, "SES_CLIENT_ERROR", cause)
	default:
		return sendErr(Transient, "SES_ERROR", cause)
	}
}

func isSESCode(err error, code string) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == code
}

// RegisterDomain creates the domain's identity with Easy DKIM (or reads the
// existing one) and answers its three DKIM CNAMEs.
func (s *SES) RegisterDomain(ctx context.Context, domain string) ([]DNSRecord, error) {
	var dkim *types.DkimAttributes
	out, err := s.client.CreateEmailIdentity(ctx, &sesv2.CreateEmailIdentityInput{EmailIdentity: aws.String(domain)})
	switch {
	case err == nil:
		dkim = out.DkimAttributes
	case isSESCode(err, "AlreadyExistsException"):
		got, gerr := s.client.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(domain)})
		if gerr != nil {
			return nil, fmt.Errorf("ses: reading the identity: %w", gerr)
		}
		dkim = got.DkimAttributes
	default:
		return nil, fmt.Errorf("ses: creating the identity: %w", err)
	}
	if dkim == nil {
		return nil, nil
	}
	records := make([]DNSRecord, 0, len(dkim.Tokens))
	for _, token := range dkim.Tokens {
		records = append(records, DNSRecord{
			Type:     "CNAME",
			Name:     token + "._domainkey." + domain,
			Value:    token + ".dkim.amazonses.com",
			Purpose:  "dkim",
			Provider: "ses",
		})
	}
	return records, nil
}

// DomainStatus is VERIFIED when SES lets the identity send, FAILED when its
// DKIM verification failed, PENDING otherwise (and for an identity SES does
// not hold).
func (s *SES) DomainStatus(ctx context.Context, domain string) (DomainState, error) {
	out, err := s.client.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(domain)})
	if err != nil {
		if isSESCode(err, "NotFoundException") {
			return DomainPending, nil
		}
		return "", fmt.Errorf("ses: reading the identity: %w", err)
	}
	switch {
	case out.VerifiedForSendingStatus:
		return DomainVerified, nil
	case out.DkimAttributes != nil && out.DkimAttributes.Status == types.DkimStatusFailed:
		return DomainFailed, nil
	default:
		return DomainPending, nil
	}
}
