package models

import "time"

type Company struct {
	ID   int     `json:"id"`
	Name string  `json:"name"`
	Slug string  `json:"slug"`
	URL  *string `json:"url"`
}

type Job struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Location       *string  `json:"location"`
	Company        *Company `json:"company,omitempty"`
	EmploymentType *string  `json:"employment_type,omitempty"`
	Description    string   `json:"description"`
	Questions      []string `json:"questions"`

	SalaryMin      *float64 `json:"salary_min"`
	SalaryMax      *float64 `json:"salary_max"`
	SalaryCurrency *string  `json:"salary_currency"`

	ATS      *string `json:"ats,omitempty"`
	URL      *string `json:"url,omitempty"`
	ApplyURL *string `json:"apply_url,omitempty"`

	Match       *MatchedJob        `json:"match,omitempty"`
	Application *ApplicationPacket `json:"application,omitempty"`

	PostedAt  *time.Time `json:"posted_at,omitempty"`
	FetchedAt *time.Time `json:"fetched_at,omitempty"`
}

// ScrapedJob is the persistence input, distinct from the hydrated analytics Job.
type ScrapedJob struct {
	ID             string     `json:"id"`
	ATS            string     `json:"ats_type"`
	ATSID          *string    `json:"ats_id"`
	URL            string     `json:"url"`
	ApplyURL       *string    `json:"apply_url"`
	Title          string     `json:"title"`
	CompanyID      int        `json:"company_id"`
	Location       *string    `json:"location"`
	CountryISO     *string    `json:"country_iso"`
	Region         *string    `json:"region"`
	EmploymentType *string    `json:"employment_type"`
	Description    *string    `json:"description"`
	Questions      []string   `json:"questions"`
	SalaryMin      *float64   `json:"salary_min"`
	SalaryMax      *float64   `json:"salary_max"`
	SalaryCurrency *string    `json:"salary_currency"`
	IsNormalized   bool       `json:"is_normalized"`
	PostedAt       *time.Time `json:"posted_at"`
	FetchedAt      *time.Time `json:"fetched_at"`
}
