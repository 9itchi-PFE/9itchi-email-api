package services

import (
	"testing"

	"9itchi-email-api/models/db"

	"github.com/stretchr/testify/assert"
)

func TestNotCompanyHost(t *testing.T) {
	for host, want := range map[string]bool{
		"9itchi-pfe.com": true, "www.9itchi-pfe.com": true, "fr.linkedin.com": true, "stage.tn": true,
		"datanomix.io": false, "stage.example.tn": false, "": false,
	} {
		assert.Equal(t, want, notCompanyHost(host), host)
	}
}

func TestTooBigAndSizeFit(t *testing.T) {
	for _, c := range []struct {
		name string
		co   db.Company
		big  bool
	}{
		{"big tech", db.Company{Domain: "google.com"}, true},
		{"sub-domain of a big group", db.Company{Domain: "careers.kpmg.com"}, true},
		{"size range above 1000", db.Company{Domain: "acme.com", SizeRange: "1001-5000"}, true},
		{"open ended range", db.Company{Domain: "acme.com", SizeRange: "10001+"}, true},
		{"mid-sized", db.Company{Domain: "algolia.com", SizeRange: "501-1000"}, false},
		{"startup", db.Company{Domain: "datanomix.io", SizeRange: "11-50"}, false},
		{"unknown size", db.Company{Domain: "acme.tn"}, false},
		{"name only", db.Company{Name: "Acme"}, false},
	} {
		assert.Equal(t, c.big, tooBig(c.co), c.name)
	}
	assert.Equal(t, 2, sizeFit("51-200"))
	assert.Equal(t, 1, sizeFit(""))
	assert.Equal(t, 0, sizeFit("1-10"))
}

func TestRelevantContact(t *testing.T) {
	for _, c := range []struct {
		name string
		p    db.Contact
		size string
		want bool
	}{
		{"hr department", db.Contact{Title: "Office Manager", Department: "hr"}, "", true},
		{"recruiter title", db.Contact{Title: "Talent Partner", Department: "other"}, "", true},
		{"founder of a small company", db.Contact{Title: "Founder & CEO", Department: "executive"}, "11-50", true},
		{"founder of a mid-sized company is not the HR", db.Contact{Title: "Founder", Department: "executive"}, "501-1000", false},
		{"head of engineering", db.Contact{Title: "Head of Engineering", Department: "engineering"}, "", true},
		{"developer", db.Contact{Title: "Full Stack Developer", Department: "engineering"}, "", false},
		{"investigator", db.Contact{Title: "Special Investigator", Department: "other"}, "", false},
		{"mailbox without a title", db.Contact{Department: "other"}, "", true},
		{"mailbox read on the site", db.Contact{Title: "Contact général", Source: "website"}, "", true},
	} {
		assert.Equal(t, c.want, relevantContact(c.p, c.size), c.name)
	}
}
