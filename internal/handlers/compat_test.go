package handlers_test

import (
	"dorker/internal/handlers"
	"dorker/internal/services"
)

// Compile-time checks ensuring domain services satisfy handler consumer interfaces.
var (
	_ handlers.JobService         = (*services.JobService)(nil)
	_ handlers.MatchService       = (*services.MatchService)(nil)
	_ handlers.ApplicationService = (*services.ApplicationService)(nil)
	_ handlers.DiscussionService  = (*services.DiscussionService)(nil)
	_ handlers.ProfileService     = (*services.ProfileService)(nil)
)
