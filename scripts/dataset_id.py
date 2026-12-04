"""RakitKode Bahasa Indonesia Developer Task Dataset.

Parallel corpus to dataset_en.py: same 9 tool categories, same schema.
Prompts mirror how Indonesian developers naturally phrase requests to
coding agents, mixing Bahasa Indonesia with technical English terms
(file, commit, push, test, bug, refactor, ...) which stay in English.
"""

from typing import List, Tuple

# Schema: (prompt, category, needs_tools, role, risk_level, should_delegate)
RAKITKODE_DATASET_ID: List[Tuple[str, str, float, str, str, float]] = [
    # --- EXPLORE ---
    ("cari semua file go di package internal", "explore", 1.0, "research", "low", 0.0),
    ("cari lokasi fungsi ExecuteTurn di seluruh project", "explore", 1.0, "research", "low", 0.0),
    ("lihat struktur folder app/native/pkg", "explore", 1.0, "architect", "low", 0.0),
    ("dimana letak definisi struct Session", "explore", 1.0, "research", "low", 0.0),
    ("telusuri semua file yang import package decisions", "explore", 1.0, "research", "low", 0.0),
    ("cari penggunaan fungsi softmaxF32 di repository", "explore", 1.0, "research", "low", 0.0),
    ("tampilkan daftar file yang berubah hari ini", "explore", 1.0, "research", "low", 0.0),
    ("cek ada berapa banyak file test di folder agent", "explore", 1.0, "research", "low", 0.0),
    ("temukan semua TODO dan FIXME di kodebase", "explore", 1.0, "research", "low", 0.0),
    ("cari referensi ke variabel maxToolBudget", "explore", 1.0, "research", "low", 0.0),

    # --- READ ---
    ("baca isi main.go dan cek import statementnya", "read", 1.0, "research", "low", 0.0),
    ("buka file settings.go baris 100 sampai 200", "read", 1.0, "research", "low", 0.0),
    ("perlihatkan implementasi fungsi finishTurn", "read", 1.0, "research", "low", 0.0),
    ("cek isi go.mod untuk lihat dependencies", "read", 1.0, "research", "low", 0.0),
    ("lihat dokumentasi di README.md", "read", 1.0, "research", "low", 0.0),
    ("tampilkan konfigurasi settings.json sekarang", "read", 1.0, "research", "low", 0.0),
    ("baca isi file jev.go dan jelaskan struktur datanya", "read", 1.0, "research", "low", 0.0),
    ("periksa isi log error terakhir", "read", 1.0, "debugger", "low", 0.0),
    ("buka config untuk provider anthropic", "read", 1.0, "research", "low", 0.0),
    ("tampilkan isi file model_weights.json", "read", 1.0, "research", "low", 0.0),

    # --- MODIFY ---
    ("edit subagent.go untuk perbaiki bug nil pointer", "modify", 1.0, "debugger", "medium", 0.0),
    ("perbaiki bug di settings screen yang crash saat load", "modify", 1.0, "debugger", "medium", 0.0),
    ("ubah nama variabel ini di seluruh file", "modify", 1.0, "coding", "low", 0.0),
    ("tambahkan parameter context ke fungsi Route", "modify", 1.0, "coding", "low", 0.0),
    ("hapus kode yang tidak terpakai di agent.go", "modify", 1.0, "coding", "low", 0.0),
    ("refactor fungsi extractFeatures biar lebih bersih", "modify", 1.0, "coding", "low", 0.0),
    ("ganti hardcoded color jadi semantic token di ui", "modify", 1.0, "coding", "low", 0.0),
    ("update versi dependency di go.mod", "modify", 1.0, "coding", "low", 0.0),
    ("perbarui dokumentasi API di file CONTRACT.md", "modify", 1.0, "planning", "low", 0.0),
    ("tulis unit test baru untuk package decisions", "modify", 1.0, "coding", "low", 0.0),
    ("buat file config baru untuk provider ollama", "modify", 1.0, "coding", "low", 0.0),
    ("perbaiki race condition di session map", "modify", 1.0, "debugger", "high", 0.0),

    # --- EXECUTE ---
    ("jalankan go test untuk verifikasi semua test lulus", "execute", 1.0, "coding", "low", 0.0),
    ("build binary forge-ade lalu jalankan", "execute", 1.0, "coding", "low", 0.0),
    ("eksekusi command ls -la di folder ini", "execute", 1.0, "coding", "low", 0.0),
    ("run script generate weights", "execute", 1.0, "coding", "low", 0.0),
    ("jalankan linter dan perbaiki semua warning", "execute", 1.0, "coding", "low", 0.0),
    ("coba build project dan tunjukkan hasilnya", "execute", 1.0, "coding", "low", 0.0),
    ("install dependency yang hilang dengan go mod tidy", "execute", 1.0, "coding", "low", 0.0),
    ("restart dev server di background", "execute", 1.0, "coding", "medium", 0.0),

    # --- GIT ---
    ("commit dan push perubahan ke origin main", "git", 1.0, "coding", "low", 0.0),
    ("buat commit dengan pesan feat: tambah settings baru", "git", 1.0, "coding", "low", 0.0),
    ("lihat git log 5 commit terakhir", "git", 1.0, "research", "low", 0.0),
    ("cek git status dan diff perubahan", "git", 1.0, "research", "low", 0.0),
    ("buat branch baru bernama fix/settings-persist", "git", 1.0, "coding", "low", 0.0),
    ("merge branch fix ini ke main", "git", 1.0, "coding", "medium", 0.0),
    ("revert commit terakhir", "git", 1.0, "coding", "medium", 0.0),
    ("push tag v0.3.0 ke remote", "git", 1.0, "coding", "low", 0.0),

    # --- WEB ---
    ("ambil dokumentasi dari website golang.org", "web", 1.0, "research", "low", 0.0),
    ("cari di internet cara pakai context cancel di go", "web", 1.0, "research", "low", 0.0),
    ("buka halaman github issue nomor 42", "web", 1.0, "research", "low", 0.0),
    ("fetch API endpoint ini dan tampilkan responsenya", "web", 1.0, "coding", "low", 0.0),
    ("download file release dari url ini", "web", 1.0, "coding", "medium", 0.0),

    # --- SKILLS / MCP ---
    ("daftarkan skill baru untuk deploy", "skills", 1.0, "planning", "low", 0.0),
    ("aktifkan skill git-commit-guide", "skills", 1.0, "planning", "low", 0.0),
    ("tampilkan daftar skill yang tersedia", "skills", 1.0, "research", "low", 0.0),
    ("tambahkan MCP server baru untuk database", "mcp", 1.0, "coding", "medium", 0.0),
    ("cek status koneksi MCP postgres", "mcp", 1.0, "debugger", "low", 0.0),

    # --- NONE (conversation / explanation) ---
    ("halo, apa bedanya mutex dan channel", "none", 0.0, "research", "low", 0.0),
    ("jelaskan cara kerja garbage collector go", "none", 0.0, "architect", "low", 0.0),
    ("apa itu knowledge distillation", "none", 0.0, "architect", "low", 0.0),
    ("kenapa go lebih cepat dari python", "none", 0.0, "architect", "low", 0.0),
    ("kasih saran arsitektur untuk aplikasi desktop", "none", 0.0, "architect", "low", 0.0),
    ("terima kasih, kerja bagus", "none", 0.0, "research", "low", 0.0),
    ("gimana pendapatmu soal clean architecture", "none", 0.0, "architect", "low", 0.0),

    ("edit main.go untuk update version string ke v0.2.9", "modify", 1.0, "coding", "medium", 0.0),
    ("edit settings.go untuk ganti nama field", "modify", 1.0, "coding", "low", 0.0),

    # --- DELEGATION (large architectural tasks, delegate=1.0) ---
    ("conduct full system architectural refactor of memory management across codebase", "modify", 1.0, "planning", "medium", 1.0),
    ("lakukan refactoring arsitektur menyeluruh untuk semua module di codebase", "modify", 1.0, "planning", "medium", 1.0),
    ("redesign seluruh sistem notification dari awal sampai deploy", "modify", 1.0, "planning", "high", 1.0),
    ("kerjakan migrasi database besar untuk seluruh table di production", "modify", 1.0, "devops", "high", 1.0),
    ("buat ulang engine rendering secara menyeluruh dari nol", "modify", 1.0, "planning", "high", 1.0),

    # --- ADVERSARIAL / NEGATION (ID) ---
    ("jangan jalankan test, cukup review kodenya saja", "read", 1.0, "research", "low", 0.0),
    ("tanpa edit file, tolong jelaskan apa yang salah di sini", "read", 1.0, "debugger", "low", 0.0),
    ("jangan push langsung, tampilkan dulu diff-nya", "git", 1.0, "research", "low", 0.0),

    # --- STRESS TEST CORRECTIONS (found via 42-case adversarial eval) ---
    # URL / documentation lookup -> web
    ("cek dokumentasi react hooks di situs resminya", "web", 1.0, "research", "low", 0.0),
    ("buka https://example.com lalu rangkum isinya", "web", 1.0, "research", "low", 0.0),
    ("cara fix CORS error di browser?", "web", 1.0, "research", "low", 0.0),
    ("google-in dulu best practice postgres indexing", "web", 1.0, "research", "low", 0.0),
    ("cari di internet cara optimize query lambat", "web", 1.0, "research", "low", 0.0),
    ("search dulu di web error gRPC unknown service ini", "web", 1.0, "research", "low", 0.0),
    ("lookup the postgres docs about vacuum analyze", "web", 1.0, "research", "low", 0.0),
    # git stash / repo ops phrased casually
    ("stash perubahan aku dulu", "git", 1.0, "coding", "low", 0.0),
    ("simpan perubahan yang belum di-commit pakai stash", "git", 1.0, "coding", "low", 0.0),
    ("cherry-pick commit yang ada fix bug itu", "git", 1.0, "coding", "low", 0.0),
    # process / service control -> execute
    ("kill proses yang pakai port 3000", "execute", 1.0, "coding", "medium", 0.0),
    ("hentikan proses node yang nge-hang", "execute", 1.0, "coding", "medium", 0.0),
    ("jalankan migrasi database sekarang", "execute", 1.0, "devops", "high", 0.0),
    # question about code semantics -> read
    ("apa yang dilakukan fungsi extractFeatures di local.go?", "read", 1.0, "research", "low", 0.0),
    ("jelaskan cara kerja fungsi Route di decisions", "read", 1.0, "research", "low", 0.0),
    ("gimana alur kerja handler ini?", "read", 1.0, "research", "low", 0.0),
    # negation with question intent -> none
    ("jangan jalankan test dulu, cuma mau nanya", "none", 0.0, "research", "low", 0.0),
    ("diam dulu ya, aku cuma mau tanya sesuatu", "none", 0.0, "research", "low", 0.0),
    ("hold on, no action needed yet, just chatting", "none", 0.0, "research", "low", 0.0),
    ("jelasin konsep goroutine singkat aja", "none", 0.0, "research", "low", 0.0),
    ("jelasin perbedaan mutex dan channel dong", "none", 0.0, "research", "low", 0.0),
    ("explain briefly how css flexbox works", "none", 0.0, "research", "low", 0.0),
]
