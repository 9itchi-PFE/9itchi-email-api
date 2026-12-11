package services

import (
	"strconv"
	"strings"

	"9itchi-email-api/models/db"
)

// notCompanyHosts are hosts that are never a company's own site: the app itself and the boards and agencies an offer
// link may point at. A pool company that carries one is looked up by name instead.
var notCompanyHosts = []string{
	"9itchi-pfe.com", "linkedin.com", "lnkd.in", "indeed.com", "tanitjobs.com", "keejob.com", "stage.tn", "hi-interns.com",
	"lecloudfacile.com", "welcometothejungle.com", "glassdoor.com", "facebook.com", "bit.ly", "forms.gle",
}

// bigCompanyHosts are the large employers a student from a Tunisian school does not reach with a spontaneous
// letter: the big tech groups, the big consultancies and the multinationals. Recruiter Radar leaves them out so its
// credits go to startups and mid-sized companies; asking for one company by name is never refused.
var bigCompanyHosts = []string{
	"google.com", "amazon.com", "amazon.fr", "meta.com", "fb.com", "apple.com", "microsoft.com", "netflix.com", "nvidia.com",
	"oracle.com", "ibm.com", "sap.com", "salesforce.com", "adobe.com", "intel.com", "cisco.com", "tesla.com", "uber.com",
	"dell.com", "hp.com", "vmware.com", "ericsson.com", "huawei.com", "siemens.com", "bosch.com", "airbus.com", "thalesgroup.com",
	"kpmg.com", "pwc.com", "deloitte.com", "ey.com", "accenture.com", "capgemini.com", "atos.net", "orange.com", "sopragroup.com",
	"sogeti.com", "cgi.com", "tcs.com", "infosys.com", "wipro.com", "cognizant.com",
}

// maxStartupSize is the most employees a company may have to count as a startup or a mid-sized company.
const maxStartupSize = 1000

// onHost reports whether the host is one of the listed hosts or a sub-domain of one.
func onHost(host string, list []string) bool {
	host = strings.ToLower(strings.TrimPrefix(host, "www."))
	for _, h := range list {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// notCompanyHost reports whether the host cannot be a company's own site.
func notCompanyHost(host string) bool { return onHost(host, notCompanyHosts) }

// sizeFloor is the lower bound of a size range ("51-200" -> 51, "10001+" -> 10001); -1 when unknown.
func sizeFloor(size string) int {
	size = strings.TrimSpace(size)
	end := 0
	for end < len(size) && size[end] >= '0' && size[end] <= '9' {
		end++
	}
	if end == 0 {
		return -1
	}
	n, err := strconv.Atoi(size[:end])
	if err != nil {
		return -1
	}
	return n
}

// tooBig reports whether a company is one of the large employers Recruiter Radar leaves out: a listed big host, or
// a size range that starts above maxStartupSize.
func tooBig(c db.Company) bool {
	if c.Domain != "" && onHost(c.Domain, bigCompanyHosts) {
		return true
	}
	return sizeFloor(c.SizeRange) > maxStartupSize
}

// sizeFit ranks a company by size: 2 when it is known to be a startup or mid-sized company (11 to 1000), 1 when its
// size is unknown, 0 when it is a handful of people.
func sizeFit(size string) int {
	switch n := sizeFloor(size); {
	case n < 0:
		return 1
	case n >= 11 && n <= maxStartupSize:
		return 2
	}
	return 0
}

// relevantContact reports whether a person is worth proposing as the one who reads a student's application: an HR
// person, a person with a hiring or leadership title (the founders of a small company, the heads of tech), or a
// mailbox without a title. An engineer, an analyst or a manager of another trade is not, even when the finder listed
// the person under the company's domain. Mailboxes read on the company's own site are kept as they are.
func relevantContact(c db.Contact, size string) bool {
	if c.Department == "hr" || c.Source == "website" {
		return true
	}
	t := strings.TrimSpace(c.Title)
	return t == "" || titleBucket(t, size) >= 2
}
