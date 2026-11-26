package models

import (
	"time"

	"github.com/google/uuid"
)

type ProfileEmploymentType string

const (
	ProfileEmploymentTypeFullTime   ProfileEmploymentType = "full_time"
	ProfileEmploymentTypePartTime   ProfileEmploymentType = "part_time"
	ProfileEmploymentTypeContract   ProfileEmploymentType = "contract"
	ProfileEmploymentTypeFreelance  ProfileEmploymentType = "freelance"
	ProfileEmploymentTypeInternship ProfileEmploymentType = "internship"
	ProfileEmploymentTypeTemporary  ProfileEmploymentType = "temporary"
)

type WorkArrangement string

const (
	WorkArrangementRemote WorkArrangement = "remote"
	WorkArrangementHybrid WorkArrangement = "hybrid"
	WorkArrangementOnSite WorkArrangement = "on_site"
)

type Availability string

const (
	AvailabilityImmediately Availability = "immediately"
	AvailabilityFromDate    Availability = "from_date"
)

type LanguageProficiency string

const (
	LanguageProficiencyBasic        LanguageProficiency = "basic"
	LanguageProficiencyIntermediate LanguageProficiency = "intermediate"
	LanguageProficiencyAdvanced     LanguageProficiency = "advanced"
	LanguageProficiencyFluent       LanguageProficiency = "fluent"
	LanguageProficiencyNative       LanguageProficiency = "native"
)

type CompensationPeriod string

const (
	CompensationPeriodHourly  CompensationPeriod = "hourly"
	CompensationPeriodMonthly CompensationPeriod = "monthly"
	CompensationPeriodAnnual  CompensationPeriod = "annual"
)

type CompensationBasis string

const (
	CompensationBasisGross CompensationBasis = "gross"
	CompensationBasisNet   CompensationBasis = "net"
)

type CareerCollection string

const (
	CareerCollectionEmployment CareerCollection = "employment_history"
	CareerCollectionEducation  CareerCollection = "education"
)

type CareerEntry struct {
	ID          uuid.UUID   `json:"id"`
	EvidenceIDs []uuid.UUID `json:"evidence_ids"`
	StartMonth  *string     `json:"start_month"`
	EndMonth    *string     `json:"end_month"`
}

type EmploymentEntry struct {
	CareerEntry
	Company        *string                `json:"company"`
	Title          *string                `json:"title"`
	Location       *string                `json:"location"`
	EmploymentType *ProfileEmploymentType `json:"employment_type"`
	IsCurrent      *bool                  `json:"is_current"`
}

type EducationEntry struct {
	CareerEntry
	Institution   *string `json:"institution"`
	Qualification *string `json:"qualification"`
	FieldOfStudy  *string `json:"field_of_study"`
}

type LanguageEntry struct {
	ID          uuid.UUID            `json:"id"`
	Language    *string              `json:"language"`
	Proficiency *LanguageProficiency `json:"proficiency"`
}

type WorkAuthorization struct {
	ID                     uuid.UUID `json:"id"`
	Country                string    `json:"country"`
	AuthorizedAsEmployee   *bool     `json:"authorized_as_employee"`
	SponsorshipNeededNow   *bool     `json:"sponsorship_needed_now"`
	SponsorshipNeededLater *bool     `json:"sponsorship_needed_later"`
	AvailableAsContractor  *bool     `json:"available_as_contractor"`
}

type CompensationExpectation struct {
	ID             uuid.UUID              `json:"id"`
	EmploymentType *ProfileEmploymentType `json:"employment_type"`
	Currency       string                 `json:"currency"`
	Minimum        *float64               `json:"minimum"`
	Maximum        *float64               `json:"maximum"`
	Period         CompensationPeriod     `json:"period"`
	Basis          CompensationBasis      `json:"basis"`
}

type ResumeEntry struct {
	ID    uuid.UUID `json:"id"`
	Label string    `json:"label"`
	URL   string    `json:"url"`
}

type ProfileDetails struct {
	Name                     *string                   `json:"name"`
	ProfileLinks             []string                  `json:"profile_links"`
	FirstName                *string                   `json:"first_name"`
	LastName                 *string                   `json:"last_name"`
	PreferredName            *string                   `json:"preferred_name"`
	Email                    *string                   `json:"email"`
	Phone                    *string                   `json:"phone"`
	ResidenceCountry         *string                   `json:"residence_country"`
	ResidenceRegion          *string                   `json:"residence_region"`
	ResidenceCity            *string                   `json:"residence_city"`
	Timezone                 *string                   `json:"timezone"`
	LinkedinURL              *string                   `json:"linkedin_url"`
	GithubURL                *string                   `json:"github_url"`
	PortfolioURL             *string                   `json:"portfolio_url"`
	DesiredRoleTitles        []string                  `json:"desired_role_titles"`
	EmploymentTypes          []ProfileEmploymentType   `json:"employment_types"`
	WorkArrangements         []WorkArrangement         `json:"work_arrangements"`
	PreferredWorkLocations   []string                  `json:"preferred_work_locations"`
	WillingToRelocate        *bool                     `json:"willing_to_relocate"`
	RelocationDestinations   []string                  `json:"relocation_destinations"`
	WillingToTravel          *bool                     `json:"willing_to_travel"`
	NoticePeriodDays         *int                      `json:"notice_period_days"`
	Availability             *Availability             `json:"availability"`
	EarliestStartDate        *string                   `json:"earliest_start_date"`
	ProfessionalHeadline     *string                   `json:"professional_headline"`
	ProfessionalSummary      *string                   `json:"professional_summary"`
	Skills                   []string                  `json:"skills"`
	EmploymentHistory        []EmploymentEntry         `json:"employment_history"`
	Education                []EducationEntry          `json:"education"`
	Languages                []LanguageEntry           `json:"languages"`
	WorkAuthorizations       []WorkAuthorization       `json:"work_authorizations"`
	CompensationExpectations []CompensationExpectation `json:"compensation_expectations"`
	Resumes                  []ResumeEntry             `json:"resumes"`
	DefaultResumeID          *uuid.UUID                `json:"default_resume_id"`
}

type UserProfile struct {
	ID        int       `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	ProfileDetails
}

type CareerRecordReference struct {
	Collection CareerCollection `json:"collection"`
	EntryID    uuid.UUID        `json:"entry_id"`
}

type EvidenceLinks struct {
	EvidenceIDs []uuid.UUID `json:"evidence_ids"`
}

type ProfileOptions struct {
	Countries []string `json:"countries"`
	Timezones []string `json:"timezones"`
}
