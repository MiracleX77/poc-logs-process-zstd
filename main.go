package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/requestid"
	"github.com/klauspost/compress/zstd"
)

// Models
type Sale struct {
	SaleID     string  `json:"sale_id"`
	Amount     float64 `json:"amount"`
	CustomerID *string `json:"customer_id,omitempty"`
}

type FileInfo struct {
	FileName    string   `json:"file_name"` // ชื่อไฟล์เต็ม
	ProcessedAt string   `json:"processed_at"`
	RecordCount int      `json:"record_count"`
	SaleIDs     []string `json:"sale_ids"`
	RequestID   string   `json:"request_id"`
}

type DailyIndex struct {
	CustomerID   string              `json:"customer_id"`
	Date         string              `json:"date"`
	LastUpdated  string              `json:"last_updated"`
	Files        map[string]FileInfo `json:"files"` // key = unique_id (filename_timestamp)
	TotalFiles   int                 `json:"total_files"`
	TotalRecords int                 `json:"total_records"`
}

// Global
var (
	db           *sql.DB
	mutex        sync.Mutex
	indexMutexes sync.Map // map[string]*sync.Mutex
)

func main() {
	// Connect MySQL
	var err error
	dsn := "root:rootpassword@tcp(localhost:3306)/pos_db?parseTime=true"
	db, err = sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// Test connection
	if err := db.Ping(); err != nil {
		log.Fatal("Cannot connect to MySQL:", err)
	}
	fmt.Println("✅ MySQL connected")

	// Create folders
	os.MkdirAll("./indexes", 0755)
	os.MkdirAll("./logs", 0755)

	// Setup Fiber
	app := fiber.New(fiber.Config{
		BodyLimit: 100 * 1024 * 1024, // 100MB
	})

	// Middleware: Request ID
	app.Use(requestid.New())

	// Middleware: Logger
	app.Use(logger.New(logger.Config{
		Format:     "[${time}] ${status} - ${latency} ${method} ${path} | ReqID: ${locals:requestid}\n",
		TimeFormat: "2006-01-02 15:04:05",
		TimeZone:   "Asia/Bangkok",
		Output:     getLogFile(),
	}))

	// Routes
	app.Post("/upload", handleUpload)
	app.Get("/health", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok"})
	})

	// Start
	fmt.Println("🚀 Server running on :8080")
	log.Fatal(app.Listen(":8080"))
}

func getLogFile() io.Writer {
	// สร้างไฟล์ log ตามวัน
	today := time.Now().Format("2006-01-02")
	logFile := filepath.Join("./logs", today+".log")

	file, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if err != nil {
		log.Println("Cannot open log file, using stdout:", err)
		return os.Stdout
	}

	// เขียนทั้ง file และ stdout
	return io.MultiWriter(file, os.Stdout)
}

func handleUpload(c *fiber.Ctx) error {
	requestID := c.Locals("requestid").(string)
	startTime := time.Now()

	logInfo(requestID, "📨 Request received")

	// 1. รับไฟล์
	file, err := c.FormFile("file")
	if err != nil {
		logError(requestID, "No file uploaded", err)
		return c.Status(400).JSON(fiber.Map{
			"error":      "no file",
			"request_id": requestID,
		})
	}

	customerID := c.FormValue("customer_id")
	if customerID == "" {
		logError(requestID, "customer_id is required", nil)
		return c.Status(400).JSON(fiber.Map{
			"error":      "customer_id is required",
			"request_id": requestID,
		})
	}

	logInfo(requestID, fmt.Sprintf("👤 Customer: %s", customerID))

	logInfo(requestID, fmt.Sprintf("📦 File: %s (%.2f KB)", file.Filename, float64(file.Size)/1024))

	// 3. อ่านไฟล์
	f, err := file.Open()
	if err != nil {
		logError(requestID, "Cannot open file", err)
		return c.Status(500).JSON(fiber.Map{
			"error":      "cannot open file",
			"request_id": requestID,
		})
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		logError(requestID, "Cannot read file", err)
		return c.Status(500).JSON(fiber.Map{
			"error":      "cannot read file",
			"request_id": requestID,
		})
	}

	// 4. Decompress
	logInfo(requestID, "🔓 Decompressing...")
	decoder, _ := zstd.NewReader(nil)
	defer decoder.Close()

	jsonData, err := decoder.DecodeAll(data, nil)
	if err != nil {
		logError(requestID, "Decompress failed", err)
		return c.Status(500).JSON(fiber.Map{
			"error":      "decompress failed",
			"request_id": requestID,
		})
	}

	logInfo(requestID, fmt.Sprintf("📋 Decompressed: %.2f KB → %.2f KB",
		float64(len(data))/1024,
		float64(len(jsonData))/1024,
	))

	// 5. Parse JSON
	logInfo(requestID, "📋 Parsing JSON...")
	var sales []Sale
	if err := json.Unmarshal(jsonData, &sales); err != nil {
		logError(requestID, "Invalid JSON", err)
		return c.Status(500).JSON(fiber.Map{
			"error":      "invalid json",
			"request_id": requestID,
		})
	}

	logInfo(requestID, fmt.Sprintf("Found %d records", len(sales)))

	// 6. Save to DB
	logInfo(requestID, fmt.Sprintf("💾 Saving %d records...", len(sales)))
	saleIDs, err := saveToDB(sales, file.Filename, requestID)
	if err != nil {
		logError(requestID, "Database error", err)
		return c.Status(500).JSON(fiber.Map{
			"error":      err.Error(),
			"request_id": requestID,
		})
	}

	logInfo(requestID, fmt.Sprintf("Saved %d records to DB", len(saleIDs)))

	// 7. Update index (แยกตาม customer)
	logInfo(requestID, "📝 Updating index...")
	if err := updateIndex(customerID, file.Filename, saleIDs, requestID); err != nil {
		logError(requestID, "Index update error", err)
		return c.Status(500).JSON(fiber.Map{
			"error":      err.Error(),
			"request_id": requestID,
		})
	}

	duration := time.Since(startTime)
	logInfo(requestID, fmt.Sprintf("✅ Done! Took %v", duration))

	logRequest(customerID, requestID, file.Filename, len(saleIDs), duration)

	return c.JSON(fiber.Map{
		"success":     true,
		"request_id":  requestID,
		"customer_id": customerID,
		"filename":    file.Filename,
		"records":     len(saleIDs),
		"sale_ids":    saleIDs,
		"duration":    duration.String(),
	})
}

func saveToDB(sales []Sale, sourceFile string, requestID string) ([]string, error) {
	saleIDs := []string{}

	// Prepare statement
	stmt, err := db.Prepare(`
        INSERT INTO pos_sales (sale_id, amount, customer_id, source_file)
        VALUES (?, ?, ?, ?)
        ON DUPLICATE KEY UPDATE sale_id=sale_id
    `)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()

	// Insert
	skipped := 0
	for _, sale := range sales {
		_, err := stmt.Exec(sale.SaleID, sale.Amount, sale.CustomerID, sourceFile)
		if err != nil {
			logWarn(requestID, fmt.Sprintf("Skip %s: %v", sale.SaleID, err))
			skipped++
			continue
		}
		saleIDs = append(saleIDs, sale.SaleID)
	}

	if skipped > 0 {
		logWarn(requestID, fmt.Sprintf("Skipped %d records", skipped))
	}

	return saleIDs, nil
}
func getCustomerMutex(customerID string) *sync.Mutex {
	val, _ := indexMutexes.LoadOrStore(customerID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

func updateIndex(customerID, fileName string, saleIDs []string, requestID string) error {
	mu := getCustomerMutex(customerID)
	mu.Lock()
	defer mu.Unlock()

	today := time.Now().Format("2006-01-02")

	// สร้างโฟลเดอร์สำหรับ customer
	customerDir := filepath.Join("./indexes", customerID)
	os.MkdirAll(customerDir, 0755)

	indexFile := filepath.Join(customerDir, today+".json")

	// Load existing index
	var index DailyIndex
	if data, err := os.ReadFile(indexFile); err == nil {
		json.Unmarshal(data, &index)
	} else {
		index = DailyIndex{
			CustomerID: customerID,
			Date:       today,
			Files:      make(map[string]FileInfo),
		}
	}

	// สร้าง unique key = timestamp
	timestamp := time.Now().Format("150405") // HHmmss
	uniqueKey := fmt.Sprintf("%s_%s", filepath.Base(fileName), timestamp)

	// Add file info
	index.Files[uniqueKey] = FileInfo{
		FileName:    fileName,
		ProcessedAt: time.Now().Format(time.RFC3339),
		RecordCount: len(saleIDs),
		SaleIDs:     saleIDs,
		RequestID:   requestID,
	}

	// Update summary
	index.LastUpdated = time.Now().Format(time.RFC3339)
	index.TotalFiles = len(index.Files)

	totalRecords := 0
	for _, f := range index.Files {
		totalRecords += f.RecordCount
	}
	index.TotalRecords = totalRecords

	// Save
	data, _ := json.MarshalIndent(index, "", "  ")
	return os.WriteFile(indexFile, data, 0644)
}

func logRequest(customerID, requestID, filename string, recordCount int, duration time.Duration) {
	today := time.Now().Format("2006-01-02")

	// สร้างโฟลเดอร์ logs/requests/CUST001/
	requestLogDir := filepath.Join("./logs/requests", customerID)
	os.MkdirAll(requestLogDir, 0755)

	requestLogFile := filepath.Join(requestLogDir, today+".log")

	// เปิดไฟล์
	file, err := os.OpenFile(requestLogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if err != nil {
		log.Printf("Cannot open request log file: %v", err)
		return
	}
	defer file.Close()

	// เขียน log
	logEntry := fmt.Sprintf("[%s] ReqID: %s | File: %s | Records: %d | Duration: %v\n",
		time.Now().Format("2006-01-02 15:04:05"),
		requestID,
		filename,
		recordCount,
		duration,
	)

	file.WriteString(logEntry)
}

// Logging helpers
func logInfo(requestID, message string) {
	log.Printf("[INFO] [%s] %s\n", requestID, message)
}

func logWarn(requestID, message string) {
	log.Printf("[WARN] [%s] %s\n", requestID, message)
}

func logError(requestID, message string, err error) {
	log.Printf("[ERROR] [%s] %s: %v\n", requestID, message, err)
}
