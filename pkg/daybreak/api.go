package daybreak

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// SyncReply lists the companies and contacts that were changed or deleted in Daybreak
// since the If-Modified-Since time of the request (IDs and modified times only). Any
// of the lists may be null (nil) when it is empty. Without If-Modified-Since, every
// company and contact is listed and the deleted lists are always empty.
type SyncReply struct {
	LastModified     time.Time   `json:"last_modified"`
	Companies        []*Modified `json:"companies"`
	DeletedCompanies []*Modified `json:"deleted_companies"`
	Contacts         []*Modified `json:"contacts"`
	DeletedContacts  []*Modified `json:"deleted_contacts"`
}

// Modified identifies a changed or deleted Daybreak company or contact by its ID and
// the time it was modified or deleted.
type Modified struct {
	ID       uuid.UUID `json:"id"`
	Modified time.Time `json:"modified"`
}

// Company is a Daybreak company record. A contact change also updates the modified
// time of its parent company.
type Company struct {
	ID               uuid.UUID       `json:"id"`
	LEI              string          `json:"lei"`
	Domain           string          `json:"domain"`
	Name             string          `json:"name"`
	Website          string          `json:"website"`
	Country          string          `json:"country"`
	BusinessCategory string          `json:"business_category"`
	VASPCategories   []string        `json:"vasp_categories"`
	NumContacts      int             `json:"num_contacts"`
	IVMS101          json.RawMessage `json:"ivms101,omitempty"`
	VerifiedOn       time.Time       `json:"verified_on"`
	Created          time.Time       `json:"created"`
	Modified         time.Time       `json:"modified"`
}

// Contact is a Daybreak contact record that belongs to a single company.
type Contact struct {
	ID        uuid.UUID       `json:"id"`
	Name      string          `json:"name"`
	Email     string          `json:"email"`
	Role      string          `json:"role"`
	IVMS101   json.RawMessage `json:"ivms101,omitempty"`
	CompanyID uuid.UUID       `json:"company_id"`
	Created   time.Time       `json:"created"`
	Modified  time.Time       `json:"modified"`
}

// Reply is the JSON body of an unsuccessful Daybreak response.
type Reply struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
}
