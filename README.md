# README — Quick Start SSD TBW & Wearout Monitor

## 1. Prasyarat
- Linux dengan `smartmontools` (`smartctl`) terinstal dan `/dev/sda` terbaca.
- Docker & Docker Compose aktif.
- (Opsional untuk testing) `curl`, `httpie`, atau **Hoppscotch**.

## 2. Cek Awal `smartctl` di Host
Pastikan perintah ini berjalan normal di host sebelum build container:
```bash
sudo smartctl -A /dev/sda | grep -iE "Written|Wear|Percent"

```

## 3. Build & Jalankan dengan Docker

```bash
git clone <repo-url> ssd-tbw-monitor
cd ssd-tbw-monitor
mkdir -p data
docker compose up -d --build

```

Cek log container:

```bash
docker compose logs -f

```

## 4. Verifikasi Cepat Endpoint

```bash
curl -s [http://127.0.0.1:8080/api/v1/health](http://127.0.0.1:8080/api/v1/health)
curl -s [http://127.0.0.1:8080/api/v1/live](http://127.0.0.1:8080/api/v1/live)

```

Buka Frontend khusus di browser sesuai port/service yang kamu pasang (misal `http://127.0.0.1:8081` atau port FE yang dikonfigurasi).

## 5. Troubleshooting Singkat

* **Container gagal baca `/dev/sda`:** pastikan `/dev/sda` di-pass ke service di `compose.yaml` (`devices: ["/dev/sda:/dev/sda"]`) dan `smartmontools` terpasang di image.
* **Angka `from_gb` di hari pertama kosong/sama:** pastikan `from_gb` terekam saat sampel pertama hari itu masuk ke RAM, dan `to_gb` diambil dari nilai terakhir sebelum jam `23:50`.
* **Perlu tes commit harian tanpa nunggu `23:50`:** panggil `POST /api/v1/daily/commit` dengan `curl` atau **Hoppscotch**.

