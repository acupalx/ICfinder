package handlers

type Product struct {
	ID       int      `json:"id"`
	Name     string   `json:"name"`
	Img      string   `json:"img"`
	PriceMin *float64 `json:"priceMin"`
	PriceMax *float64 `json:"priceMax"`
	InStock  bool     `json:"inStock"`
}
