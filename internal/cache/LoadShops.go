package cache

import (
	"ICFinder/db"
	"log"
)

var Shops []string

func RefreshShops() {
	shops, err := db.GetShops()
	if err != nil {
		log.Println("GetShops refresh error:", err)
		return
	}
	Shops = shops
}
