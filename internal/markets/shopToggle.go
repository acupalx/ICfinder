package markets

import (
	"ICFinder/internal"

//	_ "ICFinder/internal/markets/kosmodrom"
//	_ "ICFinder/internal/markets/arduino"
	_ "ICFinder/internal/markets/energoshop"
	_ "ICFinder/internal/markets/fpga"
	_ "ICFinder/internal/markets/justas"
	_ "ICFinder/internal/markets/minitech"
	_ "ICFinder/internal/markets/narazi"
	_ "ICFinder/internal/markets/nikom"
	_ "ICFinder/internal/markets/radiodetali"
	_ "ICFinder/internal/markets/rcs"
	_ "ICFinder/internal/markets/voron"
)

type Product = internal.Product
type Scraper = internal.Scraper

var Registry = internal.Registry
