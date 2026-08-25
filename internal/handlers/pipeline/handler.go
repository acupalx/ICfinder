package pipeline

import (
	"ICFinder/db"
	"ICFinder/internal"
	"ICFinder/internal/markets"
	"ICFinder/internal/upsert"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type sseWriter struct {
	mu sync.Mutex
	w  io.Writer
	fl http.Flusher
}

func (s *sseWriter) send(v interface{}) {
	data, _ := json.Marshal(v)
	s.mu.Lock()
	fmt.Fprintf(s.w, "data: %s\n\n", data)
	s.fl.Flush()
	s.mu.Unlock()
}

func (s *sseWriter) log(text string) {
	log.Println(text)
	s.send(gin.H{"type": "log", "text": text})
}

func (s *sseWriter) stepDone(step string) {
	s.send(gin.H{"type": "step_done", "step": step})
}

func (s *sseWriter) stepError(step string) {
	s.send(gin.H{"type": "step_error", "step": step})
}

func SyncHandler(onDone func()) gin.HandlerFunc {
	return func(c *gin.Context) {
		steps := c.QueryArray("steps")
		selectedShops := c.QueryArray("shops")

		if len(steps) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "no steps selected"})
			return
		}

		stepSet := map[string]bool{}
		for _, s := range steps {
			stepSet[s] = true
		}
		shopSet := map[string]bool{}
		for _, s := range selectedShops {
			shopSet[s] = true
		}

		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Writer.Header().Set("X-Accel-Buffering", "no")

		sse := &sseWriter{w: c.Writer, fl: c.Writer.(http.Flusher)}
		startTime := time.Now()

		if stepSet["scrape"] {
			sse.log("── Scrape ──")
			scraperNames := internal.RegistryOrder
			if len(shopSet) > 0 {
				var filtered []string
				for _, name := range scraperNames {
					if shopSet[name] {
						filtered = append(filtered, name)
					}
				}
				scraperNames = filtered
			}

			var wg sync.WaitGroup
			for _, name := range scraperNames {
				wg.Add(1)
				go func(name string) {
					defer wg.Done()
					sse.log(fmt.Sprintf("Starting scraper: %s", name))
					scraper := markets.Registry[name]
					categories, products := scraper.ScrapAll()
					sse.log(fmt.Sprintf("%s: %d categories, %d products", name, len(categories), len(products)))
					if len(products) > 0 {
						sse.log(fmt.Sprintf("Upserting %s…", name))
						upsert.UpsertAll(name, categories, products)
						sse.log(fmt.Sprintf("%s upsert done", name))
					}
				}(name)
			}
			wg.Wait()
			sse.stepDone("scrape")
		}

		if stepSet["reset_normalized"] {
			sse.log("── Reset Normalized Categories ──")
			if err := db.ResetNormalizedCategories(); err != nil {
				sse.log(fmt.Sprintf("Reset normalized error: %v", err))
				sse.stepError("reset_normalized")
			} else {
				sse.log("Normalized categories reset done")
				sse.stepDone("reset_normalized")
			}
		}

		if stepSet["normalize"] {
			sse.log("── Normalize Categories ──")
			if err := db.NormalizeCategories(); err != nil {
				sse.log(fmt.Sprintf("NormalizeCategories error: %v", err))
				sse.stepError("normalize")
			} else {
				sse.log("NormalizeCategories done")
				sse.stepDone("normalize")
			}
		}

		if stepSet["reset_unified"] {
			sse.log("── Reset Unified ──")
			if err := ResetUnified(sse); err != nil {
				sse.log(fmt.Sprintf("Reset error: %v", err))
				sse.stepError("reset_unified")
			} else {
				sse.stepDone("reset_unified")
			}
		}

		if stepSet["unify"] {
			sse.log("── Unify Products ──")
			result, err := RunUnifier(sse)
			if err != nil {
				sse.log(fmt.Sprintf("Unifier error: %v", err))
				sse.stepError("unify")
			} else {
				sse.log(fmt.Sprintf("Unifier done: %d groups, %d products mapped", result.GroupsCreated, result.ProductsMapped))
				sse.stepDone("unify")
			}
		}

		if stepSet["embeddings"] {
			sse.log("── Generate Embeddings ──")
			if err := db.GenerateEmbeddings(); err != nil {
				sse.log(fmt.Sprintf("Embeddings error: %v", err))
				sse.stepError("embeddings")
			} else {
				sse.log("Embeddings done")
				sse.stepDone("embeddings")
			}
		}

		if stepSet["reset_specs"] {
			sse.log("── Reset Specs ──")
			res, err := db.DB.Exec(`DELETE FROM unified_product_specs`)
			if err != nil {
				sse.log(fmt.Sprintf("Reset specs error: %v", err))
				sse.stepError("reset_specs")
			} else {
				n, _ := res.RowsAffected()
				sse.log(fmt.Sprintf("Deleted %d spec entries", n))
				sse.stepDone("reset_specs")
			}
		}

		if stepSet["specs"] {
			sse.log("── Extract Specs ──")
			if err := db.BuildSpecsKeyMapping(); err != nil {
				sse.log(fmt.Sprintf("Specs key mapping error: %v", err))
				sse.stepError("specs")
			} else {
				sse.log("Key mapping done, filling unified specs...")
				if err := db.FillUnifiedSpecs(); err != nil {
					sse.log(fmt.Sprintf("Fill specs error: %v", err))
					sse.stepError("specs")
				} else {
					sse.log("Specs extraction done")
					sse.stepDone("specs")
				}
			}
		}

		elapsed := time.Since(startTime)
		log.Printf("Sync pipeline done in %s", elapsed)
		onDone()
		sse.send(gin.H{"type": "done", "duration": elapsed.String()})
	}
}
