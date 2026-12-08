// Command gen fetches models.dev/api.json, trims it into []model.CatalogModel,
// and writes gzip-compressed JSON to snapshot.json.gz.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ailelix/AgenTavern/internal/catalog"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "catalog gen: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	req, err := http.NewRequest(http.MethodGet, "https://models.dev/api.json", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "AgenTavern")

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status: %s", resp.Status)
	}

	models, err := catalog.Parse(resp.Body)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(gz).Encode(models); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}

	if err := os.WriteFile("snapshot.json.gz", buf.Bytes(), 0644); err != nil {
		return err
	}
	fmt.Printf("wrote snapshot.json.gz (%d models, %d bytes)\n", len(models), buf.Len())
	return nil
}
