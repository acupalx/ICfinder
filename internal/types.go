package internal

import "database/sql"

type Product struct {
	Category            string
	Normalized_category string
	Name                string
	Img                 string
	URL                 string
	Price               sql.NullString
	OldPrice            sql.NullString
	Currency            string
	MinQuantity         int
	StockQuantity       sql.NullInt64
	RawSpecs            map[string]string
}

type ParsedCategory struct {
	URL        string
	Normalized string
}

type Scraper interface {
	GetName() string
	ScrapAll() ([]ParsedCategory, []Product)
}

var Registry = make(map[string]Scraper)
var RegistryOrder []string

func Register(name string, s Scraper) {
	if _, exists := Registry[name]; !exists {
		RegistryOrder = append(RegistryOrder, name)
	}
	Registry[name] = s
}
