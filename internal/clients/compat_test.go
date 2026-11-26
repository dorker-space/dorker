package clients_test

import (
	"dorker/internal/clients"
	"dorker/internal/services"
)

// Verify external SDK clients satisfy all corresponding service consumer interfaces.
var (
	_ services.TypeSafeClient       = (*clients.TypeSafeClient)(nil)
	_ services.ApplicationGenerator = (*clients.OpenAIApplicationGenerator)(nil)
	_ services.DiscussionModel      = (*clients.OpenAIDiscussionModel)(nil)
	_ services.SummaryGenerator     = (*clients.OpenAISummaryGenerator)(nil)
)
