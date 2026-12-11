package recruiters

import "9itchi-email-api/core"

// hiringContact reports whether a person a finder listed without a title filter can be the one who reads a
// student's application: an HR person, a founder or manager of the company, or a head of tech. Anyone else the
// finder listed under the domain (an engineer, an analyst, a retail manager) is not.
func hiringContact(c core.Contact) bool {
	switch c.Department {
	case "hr", "executive":
		return true
	}
	return apolloTitleRank(c.Title) > 0
}

// countryNames are the English names Apollo takes in person_locations[], by alpha-2 code.
var countryNames = map[string]string{
	"TN": "Tunisia", "FR": "France", "MA": "Morocco", "DZ": "Algeria", "DE": "Germany", "BE": "Belgium", "CH": "Switzerland",
	"CA": "Canada", "ES": "Spain", "IT": "Italy", "GB": "United Kingdom", "NL": "Netherlands", "LU": "Luxembourg",
	"AE": "United Arab Emirates", "SA": "Saudi Arabia", "EG": "Egypt", "US": "United States",
}
