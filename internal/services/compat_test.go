package services_test

import (
	"dorker/internal/repositories"
	"dorker/internal/services"
)

// Verify repository, classifier, and worker implementations satisfy all service consumer interfaces.
var (
	_ services.ProfileRepository             = (*repositories.ProfileRepository)(nil)
	_ services.MatchRepository               = (*repositories.MatchRepository)(nil)
	_ services.MatchLookupRepository         = (*repositories.MatchRepository)(nil)
	_ services.JobMatchRepository            = (*repositories.MatchRepository)(nil)
	_ services.ClassificationMatchRepository = (*repositories.MatchRepository)(nil)
	_ services.SummaryMatchRepository        = (*repositories.MatchRepository)(nil)
	_ services.JobRepository                 = (*repositories.JobRepository)(nil)
	_ services.ApplicationPacketRepository   = (*repositories.ApplicationPacketRepository)(nil)
	_ services.DiscussionRepository          = (*repositories.DiscussionRepository)(nil)
	_ services.LegacyProfileSnapshot         = (*repositories.LegacyXMLProfileRepository)(nil)
	_ services.JobClassifier                 = (*services.JobTierClassifier)(nil)
	_ services.ProfileMaterialClassifier     = (*services.ProfileClassifier)(nil)
	_ services.SummarySignal                 = (*services.SummaryWorker)(nil)
)
