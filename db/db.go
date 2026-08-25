package db

import (
	"ICFinder/db/llm"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"

	_ "github.com/lib/pq"
	"log"
	"os"
	"strings"
)

var DB *sql.DB

type Config struct {
	ServerPort int `json:"server_port"`
	Database   struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		User     string `json:"user"`
		Password string `json:"password"`
		DBName   string `json:"dbname"`
		SSLMode  string `json:"sslmode"`
	} `json:"database"`
	LLM          llm.Config  `json:"llm"`
	LLMNormalize *llm.Config `json:"llm_normalize,omitempty"`
}

func LoadConfig(filename string) (*Config, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var cfg Config
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&cfg); err != nil {
		return nil, err
	}

	if cfg.ServerPort == 0 {
		cfg.ServerPort = 8080
	}

	if v := os.Getenv("DB_HOST"); v != "" {
		cfg.Database.Host = v
	}
	if v := os.Getenv("DB_USER"); v != "" {
		cfg.Database.User = v
	}
	if v := os.Getenv("DB_PASSWORD"); v != "" {
		cfg.Database.Password = v
	}
	if v := os.Getenv("DB_NAME"); v != "" {
		cfg.Database.DBName = v
	}

	llm.Init(cfg.LLM, cfg.LLMNormalize)

	return &cfg, nil
}

func InitDB(cfg *Config) error {
	connStr := fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		cfg.Database.Host, cfg.Database.Port, cfg.Database.User,
		cfg.Database.Password, cfg.Database.DBName, cfg.Database.SSLMode,
	)

	var err error
	DB, err = sql.Open("postgres", connStr)
	if err != nil {
		return err
	}
	if err = DB.Ping(); err != nil {
		DB.Close()
		if err := ensureDatabase(cfg); err != nil {
			return err
		}
		DB, err = sql.Open("postgres", connStr)
		if err != nil {
			return err
		}
		return DB.Ping()
	}
	return nil
}

func ensureDatabase(cfg *Config) error {
	adminConn := fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=postgres sslmode=%s",
		cfg.Database.Host, cfg.Database.Port, cfg.Database.User,
		cfg.Database.Password, cfg.Database.SSLMode,
	)
	tmp, err := sql.Open("postgres", adminConn)
	if err != nil {
		return fmt.Errorf("connect to postgres db: %w", err)
	}
	defer tmp.Close()

	var exists bool
	err = tmp.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", cfg.Database.DBName).Scan(&exists)
	if err != nil {
		return fmt.Errorf("check database existence: %w", err)
	}
	if !exists {
		if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(cfg.Database.DBName) {
			return fmt.Errorf("invalid database name: %q", cfg.Database.DBName)
		}
		_, err = tmp.Exec(fmt.Sprintf("CREATE DATABASE %q", cfg.Database.DBName))
		if err != nil {
			return fmt.Errorf("create database: %w", err)
		}
		log.Printf("Created database %q", cfg.Database.DBName)
	}
	return nil
}

func CreateTables() error {
	_, err := DB.Exec(`
	CREATE EXTENSION IF NOT EXISTS pg_trgm;

	-- Distributors
	CREATE TABLE IF NOT EXISTS shops (
		shop_id   SERIAL PRIMARY KEY,
		shop_name VARCHAR(99) NOT NULL UNIQUE,
		shop_icon VARCHAR(400) DEFAULT NULL
	);

	-- Normalized component categories (filesystem-style paths from seed file)
	CREATE TABLE IF NOT EXISTS normalizedCategories (
		normalized_id   SERIAL PRIMARY KEY,
		normalized_name VARCHAR(300) NOT NULL UNIQUE
	);

	-- Distributor-specific categories
	CREATE TABLE IF NOT EXISTS categories (
		category_id   SERIAL PRIMARY KEY,
		category_name VARCHAR(199) NOT NULL,
		category_url  VARCHAR(500) NOT NULL,
		shop_id       INT          NOT NULL,
		normalized_id INT,
		created_at    TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at    TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		CONSTRAINT fk_category_shop
			FOREIGN KEY (shop_id)
			REFERENCES shops(shop_id)
			ON DELETE CASCADE,
		CONSTRAINT fk_category_normalized
			FOREIGN KEY (normalized_id)
			REFERENCES normalizedCategories(normalized_id)
			ON DELETE SET NULL,
		UNIQUE (category_name, shop_id)
	);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_unique_category_url_shop
		ON categories (category_url, shop_id);

	-- Products (listings from distributors)
	CREATE TABLE IF NOT EXISTS products (
		product_id        SERIAL PRIMARY KEY,
		product_name      VARCHAR(500) NOT NULL,
		product_img       VARCHAR(500),
		product_url       VARCHAR(500),
		product_price     VARCHAR(50),
		product_oldprice  VARCHAR(50),
		product_currency  VARCHAR(5) DEFAULT 'USD',
		min_quantity      INT DEFAULT 1,
		stock_quantity    INT,
		raw_specs         JSONB,
		category_id       INT NOT NULL,
		in_stock          BOOLEAN NOT NULL DEFAULT TRUE,
		created_at        TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at        TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		CONSTRAINT fk_product_category
			FOREIGN KEY (category_id)
			REFERENCES categories(category_id)
			ON DELETE CASCADE,
		CONSTRAINT unique_product_category
			UNIQUE (product_name, category_id)
	);

	-- Unified components (same part across distributors)
	CREATE TABLE IF NOT EXISTS unified_products (
		unified_id     SERIAL PRIMARY KEY,
		unified_name   VARCHAR(500) NOT NULL,
		created_at     TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		unified_status BOOLEAN NOT NULL DEFAULT false,
		validated      BOOLEAN NOT NULL DEFAULT FALSE
	);

	-- Unified specs (AI-normalized from raw_specs across stores)
	CREATE TABLE IF NOT EXISTS unified_product_specs (
		unified_id     INT PRIMARY KEY,
		manufacturer   VARCHAR(200),
		part_family    VARCHAR(200),
		package        VARCHAR(200),
		voltage_min    NUMERIC(8,3),
		voltage_max    NUMERIC(8,3),
		current_max    NUMERIC(12,6),
		power_max      NUMERIC(8,3),
		pin_count      INT,
		temp_min       INT,
		temp_max       INT,
		frequency      NUMERIC(15,3),
		capacitance    VARCHAR(100),
		resistance     VARCHAR(100),
		tolerance      VARCHAR(100),
		dielectric     VARCHAR(100),
		form_factor    VARCHAR(200),
		series         VARCHAR(200),
		CONSTRAINT fk_ups_unified
			FOREIGN KEY (unified_id)
			REFERENCES unified_products(unified_id)
			ON DELETE CASCADE
	);

	-- Indexes
	CREATE INDEX IF NOT EXISTS idx_products_category  ON products(category_id);
	CREATE INDEX IF NOT EXISTS idx_products_name      ON products(product_name);
	CREATE INDEX IF NOT EXISTS idx_products_in_stock  ON products(in_stock);
	CREATE INDEX IF NOT EXISTS idx_products_raw_specs ON products USING gin(raw_specs);
	CREATE INDEX IF NOT EXISTS idx_categories_shop    ON categories(shop_id);
	CREATE INDEX IF NOT EXISTS idx_unified_specs_manufacturer ON unified_product_specs(manufacturer);
	CREATE INDEX IF NOT EXISTS idx_unified_specs_package      ON unified_product_specs(package);

	CREATE INDEX IF NOT EXISTS idx_unified_name_trgm
		ON unified_products USING gin (unified_name gin_trgm_ops);

	CREATE EXTENSION IF NOT EXISTS vector;
	ALTER TABLE unified_products ADD COLUMN IF NOT EXISTS embedding vector(768);
	CREATE INDEX IF NOT EXISTS idx_unified_validated ON unified_products(validated);

	-- normalized_id on unified_products for direct category lookup
	ALTER TABLE unified_products ADD COLUMN IF NOT EXISTS normalized_id INT;
	DO $$ BEGIN
		ALTER TABLE unified_products ADD CONSTRAINT fk_unified_normalized
			FOREIGN KEY (normalized_id) REFERENCES normalizedCategories(normalized_id) ON DELETE SET NULL;
	EXCEPTION WHEN duplicate_object THEN NULL;
	END $$;
	CREATE INDEX IF NOT EXISTS idx_unified_normalized ON unified_products(normalized_id);

	-- unified_id on products directly (replaces product_unified_map)
	ALTER TABLE products ADD COLUMN IF NOT EXISTS unified_id INT;
	DO $$ BEGIN
		ALTER TABLE products ADD CONSTRAINT fk_product_unified
			FOREIGN KEY (unified_id) REFERENCES unified_products(unified_id) ON DELETE SET NULL;
	EXCEPTION WHEN duplicate_object THEN NULL;
	END $$;
	CREATE INDEX IF NOT EXISTS idx_products_unified ON products(unified_id);
	`)
	if err != nil {
		return err
	}
	return migrateUnifiedMap()
}

func migrateUnifiedMap() error {
	var exists bool
	err := DB.QueryRow(`
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_name = 'product_unified_map'
		)
	`).Scan(&exists)
	if err != nil || !exists {
		return err
	}

	res, err := DB.Exec(`
		UPDATE products p
		SET unified_id = pum.unified_id
		FROM product_unified_map pum
		WHERE p.product_id = pum.product_id
		  AND p.unified_id IS NULL
	`)
	if err != nil {
		return fmt.Errorf("migrate product_unified_map: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		log.Printf("Migrated %d products from product_unified_map to products.unified_id", n)
	}

	_, err = DB.Exec(`DROP TABLE product_unified_map`)
	if err != nil {
		return fmt.Errorf("drop product_unified_map: %w", err)
	}
	log.Println("Dropped product_unified_map table (migrated to products.unified_id)")
	return nil
}

func GetShops() ([]string, error) {
	fmt.Println("Loaded Distributors")
	rows, err := DB.Query("SELECT shop_name FROM shops")
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	var shops []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		shops = append(shops, name)
	}
	return shops, nil
}

func ResetNormalizedCategories() error {
	if _, err := DB.Exec(`UPDATE categories SET normalized_id = NULL`); err != nil {
		return fmt.Errorf("clear category mappings: %w", err)
	}
	if _, err := DB.Exec(`DELETE FROM normalizedCategories`); err != nil {
		return fmt.Errorf("delete normalized categories: %w", err)
	}
	return nil
}

func SeedNormalizedCategories() error {
	data, err := os.ReadFile("db/normalized_categories.json")
	if err != nil {
		return fmt.Errorf("read seed file: %w", err)
	}

	var categories []string
	if err := json.Unmarshal(data, &categories); err != nil {
		return fmt.Errorf("parse seed file: %w", err)
	}

	inserted := 0
	for _, name := range categories {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		res, err := DB.Exec(`
			INSERT INTO normalizedCategories (normalized_name)
			VALUES ($1)
			ON CONFLICT (normalized_name) DO NOTHING
		`, name)
		if err != nil {
			return fmt.Errorf("insert normalized category %q: %w", name, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
		}
	}
	if inserted > 0 {
		fmt.Printf("Seeded %d normalized categories\n", inserted)
	}
	return nil
}

