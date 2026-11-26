package models

import "github.com/google/uuid"

// ProfileUpdate replaces supplied fields and preserves omitted fields. Nullable
// scalars use Optional[*T] so an explicit nil clears the saved value. A supplied
// nil collection is invalid; supply a non-nil empty slice to clear a collection.
// Nested records must already carry their identities; persistence never assigns
// or replaces IDs, including the valid all-zero UUID.
type ProfileUpdate struct {
	Name                     Optional[*string]
	ProfileLinks             Optional[[]string]
	FirstName                Optional[*string]
	LastName                 Optional[*string]
	PreferredName            Optional[*string]
	Email                    Optional[*string]
	Phone                    Optional[*string]
	ResidenceCountry         Optional[*string]
	ResidenceRegion          Optional[*string]
	ResidenceCity            Optional[*string]
	Timezone                 Optional[*string]
	LinkedinURL              Optional[*string]
	GithubURL                Optional[*string]
	PortfolioURL             Optional[*string]
	DesiredRoleTitles        Optional[[]string]
	EmploymentTypes          Optional[[]ProfileEmploymentType]
	WorkArrangements         Optional[[]WorkArrangement]
	PreferredWorkLocations   Optional[[]string]
	WillingToRelocate        Optional[*bool]
	RelocationDestinations   Optional[[]string]
	WillingToTravel          Optional[*bool]
	NoticePeriodDays         Optional[*int]
	Availability             Optional[*Availability]
	EarliestStartDate        Optional[*string]
	ProfessionalHeadline     Optional[*string]
	ProfessionalSummary      Optional[*string]
	Skills                   Optional[[]string]
	EmploymentHistory        Optional[[]EmploymentEntry]
	Education                Optional[[]EducationEntry]
	Languages                Optional[[]LanguageEntry]
	WorkAuthorizations       Optional[[]WorkAuthorization]
	CompensationExpectations Optional[[]CompensationExpectation]
	Resumes                  Optional[[]ResumeEntry]
	DefaultResumeID          Optional[*uuid.UUID]
}
