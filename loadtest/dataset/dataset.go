// Package dataset is the file the seeder writes and the load runner reads: the ids and
// tokens of one seeded org. It holds bearer tokens of throwaway load-test users, so it is
// written to loadtest/seed.json by default, which loadtest/.gitignore keeps out of git.
package dataset

import (
	"encoding/json"
	"os"
)

type Event struct {
	ID           string `json:"id"`
	TicketTypeID string `json:"ticket_type_id"`
}

type Dataset struct {
	OrgID       string   `json:"org_id"`
	OrgSlug     string   `json:"org_slug"`
	OwnerToken  string   `json:"owner_token"`
	BuyerTokens []string `json:"buyer_tokens"`
	Events      []Event  `json:"events"`
	OrderIDs    []string `json:"order_ids"` // the paid orders
}

func Write(path string, d Dataset) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func Read(path string) (Dataset, error) {
	var d Dataset
	b, err := os.ReadFile(path)
	if err != nil {
		return d, err
	}
	return d, json.Unmarshal(b, &d)
}
