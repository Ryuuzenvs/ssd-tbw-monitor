# PRD — SSD TBW & Wearout Monitor API

## 1. Ringkasan & Tujuan Produk
Layanan **REST API** dan **Frontend (FE) khusus** berbasis **Go** dan **Docker** untuk memantau metrik ketahanan SSD (`Media_Wearout_Indicator`, `NAND_GB_Written_TLC`, `NAND_GB_Written_SLC`) dari `smartctl -A /dev/sda`.
- **Simpan di RAM:** Sampling tiap interval (default 10 menit) disimpan di memori (RAM) agar tidak menambah *write* ke SSD.
- **Cek kritis:** Menghitung selisih (*delta*) penulisan dalam 10 menit di RAM (misal dari `3010` ke `3060` = `+50 GB`) dan menandai status kritis untuk dibaca API & FE.
- **Rekap harian SQLite:** Mencatat ringkasan harian (`from_gb`, `to_gb`, `is_normal`, `is_critical`) ke SQLite **1x sehari** (misal jam `23:50`) agar tidak membebani TBW.

## 2. Analisis Masalah & Peluang
- **Masalah:**
  - Cek manual `smartctl` tidak memberi pemantauan tren berkala maupun alert lonjakan tulis cepat.
  - Menulis log tiap 10 menit langsung ke disk/DB justru menambah *write* ke SSD.
  - Mencampur FE khusus pemantau SSD ke aplikasi/dashboard lain bikin konteks berantakan.
- **Peluang:**
  - Mendeteksi cepat jika ada proses/bot/script yang menulis data besar dalam waktu singkat.
  - Menyimpan rekap harian ringan di SQLite tanpa *write* berulang sepanjang hari.
  - Berjalan hemat resource dalam container Docker.

## 3. Tech Stack & Deployment
- **Backend & API:** Go (standard library `net/http` + `sync.RWMutex` untuk state RAM).
- **Database Harian:** SQLite (1 baris per hari, di-commit sekitar jam `23:50`).
- **Frontend (FE):** FE statis ringan khusus untuk API ini saja (HTML/JS/CSS terpisah).
- **Container & Runtime:** Docker (`Dockerfile` multi-stage + `compose.yaml`), dengan akses ke `/dev/sda` dan `smartctl`.
- **API Testing:** `curl`, `httpie`, atau **Hoppscotch**.

## 4. Alur Kerja
1. **Collector tiap 10 menit (State di RAM):** Ambil output `smartctl -A /dev/sda`, parse angka desimal `NAND_GB_Written_TLC`, `NAND_GB_Written_SLC`, dan `Media_Wearout_Indicator`, lalu simpan di struct/slice di RAM.
2. **Evaluasi Kritis di RAM:** Bandingkan nilai TLC/SLC saat ini dengan sampel 10 menit lalu. Jika selisih melebihi ambang batas (misal `>= 50 GB` dalam 10 menit), tandai `is_critical = true` di state RAM.
3. **REST API:** Melayani pembacaan data live/RAM dan data rekap harian dari SQLite.
4. **Dedicated FE:** Mengambil data dari REST API khusus ini dan menampilkan status live, delta 10 menit, status kritis, serta tabel harian.
5. **Daily Commit Jam 23:50 ke SQLite:** Scheduler harian menyimpan rekap tanggal berjalan (`from_gb`, `to_gb`, `is_normal`, `is_critical`) ke SQLite.

## 5. Struktur Proyek
```text
ssd-tbw-monitor/
├── PRD.md
├── README.md
├── Dockerfile
├── compose.yaml
├── go.mod
├── cmd/
│   └── server/
│       └── main.go
├── internal/
│   ├── collector/
│   ├── monitor/
│   ├── scheduler/
│   ├── storage/
│   └── httpapi/
├── data/
│   └── tbw_daily.sqlite
└── frontend/
    └── index.html

```

## 6. Spesifikasi REST API

### `GET /api/v1/health`

* **Params:** Tidak ada.
* **Response (`200 OK`):**

```json
{
  "status": "ok",
  "runtime": "go",
  "interval_minutes": 10,
  "daily_commit_at": "23:50"
}

```

### `GET /api/v1/live`

Mengambil snapshot terbaru & hasil cek kritis 10 menit dari **RAM**.

* **Params:** Tidak ada.
* **Response (`200 OK`):**

```json
{
  "sampled_at": "2026-12-29T21:00:00+07:00",
  "tlc_gb": 3030,
  "slc_gb": 20574,
  "delta_10m_tlc_gb": 20,
  "threshold_10m_gb": 50,
  "is_critical": false,
  "is_normal": true
}

```

### `GET /api/v1/daily`

Mengambil histori harian dari **SQLite**.

* **Query Params:** `limit` (opsional, default `30`).
* **Response (`200 OK`):**

```json
{
  "items": [
    {
      "date": "2026-12-29",
      "from_gb": 2000,
      "to_gb": 2010,
      "is_normal": true,
      "is_critical": false
    }
  ]
}

```

### `POST /api/v1/daily/commit`

Memicu commit harian ke SQLite secara manual (untuk testing sebelum jam `23:50`).

* **Body (JSON, opsional):**

```json
{
  "date": "2026-12-29",
  "force": true
}

```

* **Response (`200 OK`):**

```json
{
  "committed": true,
  "date": "2026-12-29",
  "from_gb": 2000,
  "to_gb": 2010,
  "is_normal": true,
  "is_critical": false
}

```

## 7. Quick Test (`curl` & Hoppscotch)

```bash
curl -s http://127.0.0.1:49001/api/v1/health
curl -s http://127.0.0.1:49001/api/v1/live
curl -s "http://127.0.0.1:49001/api/v1/daily?limit=7"
curl -s -X POST http://127.0.0.1:49001/api/v1/daily/commit -H "Content-Type: application/json" -d '{"force":true}'

```

Di **Hoppscotch**, arahkan method `GET` atau `POST` ke URL yang sama (dan set header `Content-Type: application/json` untuk `POST`).



