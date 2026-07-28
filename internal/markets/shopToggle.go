package markets

import (
	"ICFinder/internal"

	_ "ICFinder/internal/markets/kosmodrom"
	_ "ICFinder/internal/markets/rcs"
	// _ "ICFinder/internal/markets/mouser"
	// _ "ICFinder/internal/markets/digikey"
	// _ "ICFinder/internal/markets/lcsc"
	// _ "ICFinder/internal/markets/tme"
)

type Product = internal.Product
type Scraper = internal.Scraper

var Registry = internal.Registry
