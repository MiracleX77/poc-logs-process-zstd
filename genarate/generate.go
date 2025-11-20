// generate.go
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"
)

type Sale struct {
	SaleID     string  `json:"sale_id"`
	Amount     float64 `json:"amount"`
	CustomerID *string `json:"customer_id,omitempty"`
}

func main() {
	// Flags
	count := flag.Int("count", 10, "Number of records to generate")
	customer := flag.String("customer", "", "Customer ID (e.g., CUST001)")
	output := flag.String("output", "", "Custom output path (optional)")
	flag.Parse()

	// ถ้าไม่ระบุ customer ให้สุ่ม
	var customerID string
	if *customer == "" {
		customerID = fmt.Sprintf("CUST%03d", rand.Intn(999)+1)
	} else {
		customerID = *customer
	}

	// สร้างชื่อไฟล์ตาม pattern: customer/date/timestamp.json.zst
	now := time.Now()
	date := now.Format("2006-01-02")
	timestamp := now.Format("150405") // HHmmss

	var outputPath string
	if *output != "" {
		outputPath = *output
	} else {
		// สร้าง path: data/CUST001/2025-11-18/150405.json.zst
		outputPath = filepath.Join("data", customerID, date, fmt.Sprintf("%s.json.zst", timestamp))
	}

	fmt.Printf("🔨 Generating %d sales records for %s...\n", *count, customerID)

	// Generate sales data
	sales := generateSales(*count, customerID)

	// Convert to JSON
	jsonData, err := json.MarshalIndent(sales, "", "  ")
	if err != nil {
		fmt.Println("❌ JSON marshal error:", err)
		os.Exit(1)
	}

	fmt.Printf("📋 JSON size: %.2f KB\n", float64(len(jsonData))/1024)

	// Compress with zstd
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		fmt.Println("❌ Zstd encoder error:", err)
		os.Exit(1)
	}
	defer encoder.Close()

	compressed := encoder.EncodeAll(jsonData, nil)

	// สร้างโฟลเดอร์ (ถ้ายังไม่มี)
	dir := filepath.Dir(outputPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		fmt.Println("❌ Create directory error:", err)
		os.Exit(1)
	}

	// Save to file
	if err := os.WriteFile(outputPath, compressed, 0644); err != nil {
		fmt.Println("❌ Write file error:", err)
		os.Exit(1)
	}

	fmt.Printf("✅ File created: %s\n", outputPath)
	fmt.Printf("   Customer: %s\n", customerID)
	fmt.Printf("   Date: %s\n", date)
	fmt.Printf("   Original size: %.2f KB\n", float64(len(jsonData))/1024)
	fmt.Printf("   Compressed size: %.2f KB\n", float64(len(compressed))/1024)
	fmt.Printf("   Compression ratio: %.1f%%\n", float64(len(compressed))/float64(len(jsonData))*100)
}

func generateSales(count int, customerPrefix string) []Sale {
	rand.Seed(time.Now().UnixNano())
	sales := make([]Sale, count)

	for i := 0; i < count; i++ {
		saleID := fmt.Sprintf("SALE%06d", rand.Intn(999999)+1)
		amount := float64(rand.Intn(5000)+100) + rand.Float64()

		var customerID *string
		if rand.Float32() > 0.2 { // 80% มี customer_id
			// ใช้ customer ที่กำหนด + index
			custID := fmt.Sprintf("%s-%03d", customerPrefix, rand.Intn(100)+1)
			customerID = &custID
		}

		sales[i] = Sale{
			SaleID:     saleID,
			Amount:     float64(int(amount*100)) / 100, // 2 decimal places
			CustomerID: customerID,
		}
	}

	return sales
}
