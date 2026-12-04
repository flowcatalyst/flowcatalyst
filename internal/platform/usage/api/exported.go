package api

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
)

// The console's Usage pages call the routes' own code through these, so the permission checks,
// the confinement, validation, events and audit are the API's.

// ReadStatement is GET /api/usage/statements/{clientId}/{period}.
func (s *State) ReadStatement(ctx context.Context, clientID, period string) (StatementResponse, error) {
	st, err := s.statementFor(ctx, &statementInput{ClientID: clientID, Period: period})
	if err != nil {
		return StatementResponse{}, err
	}
	return *st, nil
}

// StatementCSV is GET /api/usage/statements/{clientId}/{period}/csv: the body and the
// Content-Disposition header.
func (s *State) StatementCSV(ctx context.Context, clientID, period string) ([]byte, string, error) {
	out, err := s.statementCSV(ctx, &statementInput{ClientID: clientID, Period: period})
	if err != nil {
		return nil, "", err
	}
	return out.Body, out.ContentDisposition, nil
}

// ListStatements is GET /api/usage/statements.
func (s *State) ListStatements(ctx context.Context, clientID, period string) ([]StatementSummary, error) {
	out, err := s.listStatements(ctx, &listStatementsInput{ClientID: clientID, Period: period})
	if err != nil {
		return nil, err
	}
	return out.Body.Statements, nil
}

// RecordAdjustment is POST /api/usage/adjustments.
func (s *State) RecordAdjustment(ctx context.Context, req AdjustmentRequest) (AdjustmentResponse, error) {
	out, err := s.recordAdjustment(ctx, &apicommon.In[AdjustmentRequest]{Body: req})
	if err != nil {
		return AdjustmentResponse{}, err
	}
	return out.Body, nil
}

// ListAdjustments is GET /api/usage/adjustments.
func (s *State) ListAdjustments(ctx context.Context, clientID, period string) ([]AdjustmentResponse, error) {
	out, err := s.listAdjustments(ctx, &listAdjustmentsInput{ClientID: clientID, Period: period})
	if err != nil {
		return nil, err
	}
	return out.Body.Adjustments, nil
}
