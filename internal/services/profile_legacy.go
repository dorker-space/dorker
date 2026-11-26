package services

import "dorker/internal/models"

// LegacyProfileSnapshot exposes candidate profile materials from the legacy XML snapshot.
// This interface exists only until Jev selection and discussion initialization migrate to DB-backed evidence.
type LegacyProfileSnapshot interface {
	GetCV() (models.Material, error)
	GetPreferences() (models.Material, error)
	GetExperience() []models.Material
	GetProjects() []models.Material
	GetCoverLetterExamples() []models.Material
	GetDossier() []models.Material
	GetCoursework() []models.Material
	FullDump() string
}
