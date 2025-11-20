# POC: Log Management System with Zstd Compression

> ตัวอย่างระบบจัดการ log files ด้วย Zstandard compression และ indexing แบบ multi-tenant

## 📌 วัตถุประสงค์

โปรเจคนี้เป็น **Proof of Concept** เพื่อแสดงแนวทางการออกแบบระบบ log management ที่:

1. **รับไฟล์ log ที่บีบอัดด้วย Zstandard** - ลดขนาดไฟล์ก่อนส่ง
2. **แยก log ตาม customer** - Multi-tenant architecture
3. **สร้าง index file** - เพื่อค้นหา log ได้เร็ว โดยไม่ต้อง query database
4. **จัดเก็บแบบมีโครงสร้าง** - แยกตามวันที่และ customer

## 🏗️ Architecture Overview

```
Client                    API Server                   Storage
  │                          │                            │
  │  1. Upload .json.zst     │                            │
  ├─────────────────────────>│                            │
  │                          │                            │
  │                          │ 2. Decompress (zstd)       │
  │                          │ 3. Parse JSON              │
  │                          │ 4. Save to MySQL           │
  │                          │                            │
  │                          │ 5. Create/Update Index     │
  │                          ├───────────────────────────>│
  │                          │   indexes/CUST001/         │
  │                          │     2025-11-20.json        │
  │                          │                            │
  │                          │ 6. Log Request             │
  │                          ├───────────────────────────>│
  │                          │   logs/requests/CUST001/   │
  │                          │     2025-11-20.log         │
  │  Response (metadata)     │                            │
  │<─────────────────────────┤                            │
```

## 📁 โครงสร้าง Directory

```
poc-logs/
├── main.go                    # API Server
├── docker-compose.yaml        # MySQL setup
├── init.sql                   # Database schema
├── go.mod
│
├── genarate/                  # 🔧 Tool สำหรับสร้างไฟล์ทดสอบ
│   ├── generate.go
│   └── data/                  # ไฟล์ที่ generate ไว้
│       ├── CUST194/
│       │   └── 2025-11-20/
│       │       └── 094820.json.zst
│       └── CUST964/
│           └── 2025-11-18/
│               ├── 170559.json.zst
│               └── 171010.json.zst
│
├── indexes/                   # 📇 Index files (JSON)
│   ├── CUST194/
│   │   └── 2025-11-20.json   # Index สำหรับวันที่ 20 พ.ย. 2025
│   └── CUST964/
│       └── 2025-11-18.json
│
└── logs/                      # 📋 Log files
    ├── 2025-11-20.log        # Server logs
    └── requests/              # Request logs แยกตาม customer
        ├── CUST194/
        └── CUST964/
```

## 🔑 Core Concepts

### 1. **Zstandard Compression**

ใช้ [zstd](https://github.com/klauspost/compress/tree/master/zstd) เพื่อบีบอัดไฟล์ JSON ก่อนส่ง:

```go
// การบีบอัด (ฝั่ง Client/Generator)
encoder, _ := zstd.NewWriter(nil)
compressed := encoder.EncodeAll(jsonData, nil)

// การแตกไฟล์ (ฝั่ง Server)
decoder, _ := zstd.NewReader(nil)
jsonData, _ := decoder.DecodeAll(compressedData, nil)
```

**ผลลัพธ์:** ประหยัดพื้นที่และ bandwidth 70-85%

### 2. **Index File Pattern**

แทนที่จะ query database ทุกครั้ง ใช้ **JSON index** เก็บ metadata:

```json
{
  "customer_id": "CUST194",
  "date": "2025-11-20",
  "last_updated": "2025-11-20T09:48:32+07:00",
  "total_files": 2,
  "total_records": 150,
  "files": {
    "sales_data.json.zst_094820": {
      "file_name": "sales_data.json.zst",
      "processed_at": "2025-11-20T09:48:32+07:00",
      "record_count": 75,
      "sale_ids": ["SALE000123", "SALE000456", ...],
      "request_id": "abc-123-def"
    }
  }
}
```

**ข้อดี:**
- ค้นหาว่าวันไหนมี log อะไรบ้างได้เร็ว
- ไม่ต้อง query database
- ลด database load

### 3. **Multi-Tenant Architecture**

แยกข้อมูลตาม `customer_id`:

```go
// แต่ละ customer มี index แยกกัน
indexes/CUST001/2025-11-20.json
indexes/CUST002/2025-11-20.json

// Log แยกกันด้วย
logs/requests/CUST001/2025-11-20.log
logs/requests/CUST002/2025-11-20.log
```

**ใช้ Mutex ป้องกัน race condition:**
```go
// แต่ละ customer มี mutex ของตัวเอง
var indexMutexes sync.Map // map[customerID]*sync.Mutex

func getCustomerMutex(customerID string) *sync.Mutex {
    val, _ := indexMutexes.LoadOrStore(customerID, &sync.Mutex{})
    return val.(*sync.Mutex)
}
```

### 4. **Request Tracking**

ทุก request มี **unique request ID** สำหรับ tracing:

```go
app.Use(requestid.New())

// ใน handler
requestID := c.Locals("requestid").(string)

// Log ทุกขั้นตอนด้วย request ID
logInfo(requestID, "📨 Request received")
logInfo(requestID, "🔓 Decompressing...")
logInfo(requestID, "💾 Saving to DB...")
```

## 📊 Data Flow

### Upload Process

```
1. Client upload file.json.zst + customer_id
   ↓
2. Server รับไฟล์และ generate request_id
   ↓
3. Decompress (zstd) → JSON
   ↓
4. Parse JSON → []Sale
   ↓
5. INSERT INTO MySQL (with deduplication)
   ↓
6. Update index file (indexes/CUST001/2025-11-20.json)
   ↓
7. Log request (logs/requests/CUST001/2025-11-20.log)
   ↓
8. Return response with metadata
```

### ตัวอย่าง Response

```json
{
  "success": true,
  "request_id": "d4f8a9b2-1234-5678-90ab-cdef12345678",
  "customer_id": "CUST194",
  "filename": "sales_data.json.zst",
  "records": 75,
  "sale_ids": ["SALE000123", "SALE000456", ...],
  "duration": "234ms"
}
```

## 🔧 Tool: Data Generator

ใช้สร้างไฟล์ทดสอบ:

```bash
# สร้าง 100 records สำหรับ CUST001
cd genarate
go run generate.go -count 100 -customer CUST001

# Output: genarate/data/CUST001/2025-11-20/094820.json.zst
```

Generator จะ:
1. สร้าง random sales data (JSON)
2. บีบอัดด้วย zstd
3. บันทึกตาม pattern: `data/{customer}/{date}/{timestamp}.json.zst`

## 🎯 Use Cases

### 1. รับ POS Sales Logs

```
ร้านค้า (POS) → สร้างไฟล์ sales logs → บีบอัด → ส่งไป server
Server → แตกไฟล์ → บันทึก DB → สร้าง index
```

### 2. System Monitoring Logs

```
Application → Export logs (JSON) → Compress → Upload
Server → Process → Searchable via index
```

### 3. IoT Device Logs

```
Devices → Batch logs → Compress → Upload ตาม schedule
Server → Organize by device_id และ date
```

## 🧩 Key Components

### API Endpoint

```go
POST /upload
Form Data:
  - file: .json.zst file
  - customer_id: string
```

### Database Schema

```sql
CREATE TABLE pos_sales (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    sale_id VARCHAR(100) UNIQUE NOT NULL,
    amount DECIMAL(10, 2) NOT NULL,
    customer_id VARCHAR(100),
    source_file VARCHAR(500),
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
```

### Logging Strategy

**3 ระดับ logs:**

1. **Server logs** (`logs/2025-11-20.log`)
   - ทุก request ที่เข้ามา
   - Error/Warning ระดับ system

2. **Request logs** (`logs/requests/CUST001/2025-11-20.log`)
   - แยกตาม customer
   - Record metadata ของแต่ละ upload

3. **Index files** (`indexes/CUST001/2025-11-20.json`)
   - Searchable metadata
   - ไม่ใช่ log แต่ใช้ค้นหา log ได้

## 💡 Lessons Learned

### ทำไมใช้ Zstd?

| Feature | Zstd | Gzip | Brotli |
|---------|------|------|--------|
| Compression Ratio | ⭐⭐⭐⭐⭐ | ⭐⭐⭐ | ⭐⭐⭐⭐⭐ |
| Compression Speed | ⭐⭐⭐⭐⭐ | ⭐⭐⭐ | ⭐⭐ |
| Decompression Speed | ⭐⭐⭐⭐⭐ | ⭐⭐⭐⭐ | ⭐⭐⭐⭐ |

**Zstd = Balance ที่ดีระหว่าง compression ratio และ speed**

### ทำไมต้องมี Index File?

```
❌ ไม่มี Index: SELECT * FROM logs WHERE date='2025-11-20' AND customer='CUST001'
   → Slow query, high DB load

✅ มี Index: Read indexes/CUST001/2025-11-20.json
   → Instant, zero DB query
```

### ทำไมแยกตาม Customer?

```
✅ Customer A upload 10GB → ไม่กระทบ Customer B
✅ Mutex แยกกัน → No contention
✅ Scale ได้ → แต่ละ customer เป็น partition
```

## 📈 Performance Considerations

1. **File Size Limit**: 100MB (configurable)
   ```go
   app := fiber.New(fiber.Config{
       BodyLimit: 100 * 1024 * 1024,
   })
   ```

2. **Concurrent Safety**: ใช้ mutex ป้องกัน race condition ตอนเขียน index

3. **Database**: ใช้ `ON DUPLICATE KEY UPDATE` เพื่อ handle duplicate sales

4. **Compression**: Zstd default level (balance speed/ratio)

## 🎓 สิ่งที่ใช้ได้จาก POC นี้

### 1. Zstd Compression Pattern
```go
// สามารถนำไปใช้กับไฟล์ใดก็ได้
encoder, _ := zstd.NewWriter(nil)
compressed := encoder.EncodeAll(data, nil)
```

### 2. Index File Pattern
- ลด database query
- เหมาะกับ time-series data
- Search metadata ได้เร็ว

### 3. Multi-Tenant Structure
```
data/
  {tenant_id}/
    {date}/
      {timestamp}.ext
```

### 4. Request Tracking
- ใช้ request ID ทุก log
- ง่ายต่อการ debug
- Trace request ได้ตลอด flow

---