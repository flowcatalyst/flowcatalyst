package provider

import (
	"bytes"
	"context"
	"errors"
	"net/mail"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSES is an SESAPI with scripted answers.
type fakeSES struct {
	sendIn    *sesv2.SendEmailInput
	sendOut   *sesv2.SendEmailOutput
	sendErr   error
	createIn  *sesv2.CreateEmailIdentityInput
	createOut *sesv2.CreateEmailIdentityOutput
	createErr error
	getIn     *sesv2.GetEmailIdentityInput
	getOut    *sesv2.GetEmailIdentityOutput
	getErr    error
}

func (f *fakeSES) SendEmail(_ context.Context, in *sesv2.SendEmailInput, _ ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error) {
	f.sendIn = in
	return f.sendOut, f.sendErr
}

func (f *fakeSES) CreateEmailIdentity(_ context.Context, in *sesv2.CreateEmailIdentityInput, _ ...func(*sesv2.Options)) (*sesv2.CreateEmailIdentityOutput, error) {
	f.createIn = in
	return f.createOut, f.createErr
}

func (f *fakeSES) GetEmailIdentity(_ context.Context, in *sesv2.GetEmailIdentityInput, _ ...func(*sesv2.Options)) (*sesv2.GetEmailIdentityOutput, error) {
	f.getIn = in
	return f.getOut, f.getErr
}

func newTestSES(t *testing.T, f *fakeSES, configSet string) *SES {
	t.Helper()
	s, err := NewSES(context.Background(), SESConfig{ConfigurationSet: configSet, Client: f})
	require.NoError(t, err)
	return s
}

func TestSESSend(t *testing.T) {
	t.Parallel()
	f := &fakeSES{sendOut: &sesv2.SendEmailOutput{MessageId: aws.String("ses-1")}}
	s := newTestSES(t, f, "mail-events")
	assert.Equal(t, "ses", s.Name())

	sent, err := s.Send(context.Background(), testMessage())
	require.NoError(t, err)
	assert.Equal(t, "ses-1", sent.ProviderMessageID)

	in := f.sendIn
	require.NotNil(t, in)
	assert.Equal(t, []string{"ann@example.org"}, in.Destination.ToAddresses)
	assert.Empty(t, in.Destination.CcAddresses)
	assert.Empty(t, in.Destination.BccAddresses)
	assert.Equal(t, "orders@example.com", aws.ToString(in.FromEmailAddress))
	assert.Equal(t, "mail-events", aws.ToString(in.ConfigurationSetName))
	assert.Equal(t, []types.MessageTag{
		{Name: aws.String("fc_delivery_id"), Value: aws.String("mld_0ABC")},
		{Name: aws.String("fc_message_id"), Value: aws.String("msg_0DEF")},
	}, in.EmailTags)

	want, err := BuildMIME(testMessage())
	require.NoError(t, err)
	require.NotNil(t, in.Content.Raw)
	cut := bytes.Index(want, []byte("Content-Type"))
	require.Positive(t, cut)
	require.Greater(t, len(in.Content.Raw.Data), cut)
	assert.Equal(t, want[:cut], in.Content.Raw.Data[:cut], "the headers are BuildMIME's")
	msg, err := mail.ReadMessage(bytes.NewReader(in.Content.Raw.Data))
	require.NoError(t, err)
	assert.Equal(t, `"Ann" <ann@example.org>, <bob@example.org>`, msg.Header.Get("To"))
	assert.Equal(t, "<carol@example.org>", msg.Header.Get("Cc"))
}

func TestSESSendNoConfigurationSetSanitisedTags(t *testing.T) {
	t.Parallel()
	f := &fakeSES{sendOut: &sesv2.SendEmailOutput{}}
	s := newTestSES(t, f, "")
	m := testMessage()
	m.DeliveryID, m.MessageID = "mld.1/2", ""
	_, err := s.Send(context.Background(), m)
	require.NoError(t, err)
	assert.Nil(t, f.sendIn.ConfigurationSetName)
	assert.Equal(t, []types.MessageTag{{Name: aws.String("fc_delivery_id"), Value: aws.String("mld_1_2")}}, f.sendIn.EmailTags)
}

func TestSESSendRefusesBadMIME(t *testing.T) {
	t.Parallel()
	f := &fakeSES{}
	s := newTestSES(t, f, "")
	m := testMessage()
	m.Subject = "a\nb"
	_, err := s.Send(context.Background(), m)
	require.Error(t, err)
	assert.Equal(t, Unusable, KindOf(err))
	assert.Nil(t, f.sendIn, "nothing is sent")
}

type testAPIError struct {
	code, message string
	fault         smithy.ErrorFault
}

func (e *testAPIError) Error() string                 { return e.code + ": " + e.message }
func (e *testAPIError) ErrorCode() string             { return e.code }
func (e *testAPIError) ErrorMessage() string          { return e.message }
func (e *testAPIError) ErrorFault() smithy.ErrorFault { return e.fault }

func TestSESSendErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		kind ErrorKind
		code string
	}{
		{"recipient rejected", &types.MessageRejected{Message: aws.String("Email address is not verified. The following identities failed the check in region EU-WEST-1: ann@example.org")}, Refused, "SES_MESSAGE_REJECTED"},
		{"sender rejected", &types.MessageRejected{Message: aws.String("Email address is not verified. The following identities failed the check in region EU-WEST-1: Orders@example.com")}, Unusable, "SES_SENDER_REJECTED"},
		{"mail from not verified", &types.MailFromDomainNotVerifiedException{Message: aws.String("x")}, Unusable, "SES_MAIL_FROM_NOT_VERIFIED"},
		{"account suspended", &types.AccountSuspendedException{}, Unusable, "SES_ACCOUNT_SUSPENDED"},
		{"sending paused", &types.SendingPausedException{}, Unusable, "SES_SENDING_PAUSED"},
		{"access denied", &testAPIError{code: "AccessDeniedException", fault: smithy.FaultClient}, Unusable, "SES_ACCESS_DENIED"},
		{"identity not found", &types.NotFoundException{}, Unusable, "SES_IDENTITY_NOT_FOUND"},
		{"bad request", &types.BadRequestException{}, Unusable, "SES_BAD_REQUEST"},
		{"too many requests", &types.TooManyRequestsException{}, Transient, "SES_THROTTLED"},
		{"limit exceeded", &types.LimitExceededException{}, Transient, "SES_THROTTLED"},
		{"throttling", &testAPIError{code: "ThrottlingException", fault: smithy.FaultClient}, Transient, "SES_THROTTLED"},
		{"internal", &types.InternalServiceErrorException{}, Transient, "SES_SERVER_ERROR"},
		{"server fault", &testAPIError{code: "ServiceUnavailable", fault: smithy.FaultServer}, Transient, "SES_SERVER_ERROR"},
		{"unknown client fault", &testAPIError{code: "SomethingNew", fault: smithy.FaultClient}, Unusable, "SES_CLIENT_ERROR"},
		{"unknown fault", &testAPIError{code: "SomethingNew"}, Transient, "SES_ERROR"},
		{"transport", errors.New("dial tcp: connection refused"), Transient, "SES_TRANSPORT"},
		{"deadline", context.DeadlineExceeded, Transient, "SES_TRANSPORT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newTestSES(t, &fakeSES{sendErr: tc.err}, "")
			_, err := s.Send(context.Background(), testMessage())
			require.Error(t, err)
			var se *SendError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, tc.kind, se.Kind)
			assert.Equal(t, tc.code, se.Code)
			assertNoPrivateText(t, err)
		})
	}
}

func TestSESRegisterDomain(t *testing.T) {
	t.Parallel()
	dkim := &types.DkimAttributes{Tokens: []string{"t1", "t2", "t3"}}
	want := []DNSRecord{
		{Type: "CNAME", Name: "t1._domainkey.example.com", Value: "t1.dkim.amazonses.com", Purpose: "dkim", Provider: "ses"},
		{Type: "CNAME", Name: "t2._domainkey.example.com", Value: "t2.dkim.amazonses.com", Purpose: "dkim", Provider: "ses"},
		{Type: "CNAME", Name: "t3._domainkey.example.com", Value: "t3.dkim.amazonses.com", Purpose: "dkim", Provider: "ses"},
	}

	t.Run("created", func(t *testing.T) {
		t.Parallel()
		f := &fakeSES{createOut: &sesv2.CreateEmailIdentityOutput{DkimAttributes: dkim}}
		got, err := newTestSES(t, f, "").RegisterDomain(context.Background(), "example.com")
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.Equal(t, "example.com", aws.ToString(f.createIn.EmailIdentity))
		assert.Nil(t, f.getIn)
	})
	t.Run("already exists", func(t *testing.T) {
		t.Parallel()
		f := &fakeSES{
			createErr: &types.AlreadyExistsException{},
			getOut:    &sesv2.GetEmailIdentityOutput{DkimAttributes: dkim},
		}
		got, err := newTestSES(t, f, "").RegisterDomain(context.Background(), "example.com")
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.Equal(t, "example.com", aws.ToString(f.getIn.EmailIdentity))
	})
	t.Run("fails", func(t *testing.T) {
		t.Parallel()
		f := &fakeSES{createErr: &types.BadRequestException{}}
		_, err := newTestSES(t, f, "").RegisterDomain(context.Background(), "example.com")
		require.Error(t, err)
	})
}

func TestSESDomainStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		out  *sesv2.GetEmailIdentityOutput
		err  error
		want DomainState
	}{
		{"verified", &sesv2.GetEmailIdentityOutput{VerifiedForSendingStatus: true}, nil, DomainVerified},
		{"pending", &sesv2.GetEmailIdentityOutput{DkimAttributes: &types.DkimAttributes{Status: types.DkimStatusPending}}, nil, DomainPending},
		{"failed", &sesv2.GetEmailIdentityOutput{DkimAttributes: &types.DkimAttributes{Status: types.DkimStatusFailed}}, nil, DomainFailed},
		{"not found", nil, &types.NotFoundException{}, DomainPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := newTestSES(t, &fakeSES{getOut: tc.out, getErr: tc.err}, "").DomainStatus(context.Background(), "example.com")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	_, err := newTestSES(t, &fakeSES{getErr: &types.TooManyRequestsException{}}, "").DomainStatus(context.Background(), "example.com")
	require.Error(t, err)
}

func TestNewSESNeedsRegion(t *testing.T) {
	t.Parallel()
	_, err := NewSES(context.Background(), SESConfig{})
	require.Error(t, err)
}
