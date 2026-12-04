"""Bilingual Indonesian + English code-switching, slang, typo, and weird edge-case prompts.

Tuple format: (prompt, category, needs_tools, role, risk, delegate)
"""
from typing import List, Tuple

Row = Tuple[str, str, float, str, str, float]

RAKITKODE_DATASET_ID_EDGE: List[Row] = [
    # --- explore (slang, typos, code-switching, indirect phrasing) ---
    ("cuy tolong cariin semua file yang manggil fungsi NewRouter", "explore", 1.0, "research", "low", 0.0),
    ("tlg grep kata password di seluruh repo ini dong", "explore", 1.0, "research", "low", 0.0),
    ("dimana sih letak file config buat database?", "explore", 1.0, "research", "low", 0.0),
    ("bro struct DecisionConfig tuh didefinisiin di file mana ya?", "explore", 1.0, "research", "low", 0.0),
    ("cek struktur folder project ini dong, berantakan gak?", "explore", 1.0, "research", "low", 0.0),
    ("cari semua TODO atau FIXME yang masih nyangkut di codebase", "explore", 1.0, "research", "low", 0.0),
    ("file test buat package decisions ada apa aja sih?", "explore", 1.0, "research", "low", 0.0),
    ("tolong telusuri di mana env var TYPESAFE_API_KEY dipakai", "explore", 1.0, "research", "low", 0.0),
    ("list semua endpoint HTTP yang ada di repo ini", "explore", 1.0, "research", "low", 0.0),
    ("nyari file markdown di project ini yang bahas architecture", "explore", 1.0, "research", "low", 0.0),
    ("ada gak sih hardcoded secret atau token di repo ini? coba scan", "explore", 1.0, "research", "low", 0.0),
    ("ksh tau semua tempat yg import package agent dong", "explore", 1.0, "research", "low", 0.0),
    ("grep error handling di folder agent/session", "explore", 1.0, "research", "low", 0.0),
    ("file mana aja yg berubah kalau kita mau ganti model LLM?", "explore", 1.0, "research", "low", 0.0),
    ("scan repo buat nyari fungsi yang belum ada unit testnya", "explore", 1.0, "research", "low", 0.0),

    # --- read (inspect, explain existing code, view config/logs) ---
    ("liatin isi file .github/workflows/ci.yml dong", "read", 1.0, "research", "low", 0.0),
    ("buka main.go terus jelasin flow startup-nya", "read", 1.0, "research", "low", 0.0),
    ("tampilin source code fungsi SetJevConfig dong", "read", 1.0, "research", "low", 0.0),
    ("baca go.mod, kita pake dependency apa aja sekarang?", "read", 1.0, "research", "low", 0.0),
    ("cek isi .env.example ada key apa aja", "read", 1.0, "research", "low", 0.0),
    ("eh fungsi ExtractFeatures di small_model.go ngapain aja sih? tolong bacain", "read", 1.0, "research", "low", 0.0),
    ("review kode di decisions/feedback.go dong, ada bug logic gak?", "read", 1.0, "reviewer", "low", 0.0),
    ("coba liat README.md bagian cara install", "read", 1.0, "research", "low", 0.0),
    ("apa bedanya local.go sama jev.go di folder decisions?", "read", 1.0, "research", "low", 0.0),
    ("baca log error terakhir di stderr.log dong", "read", 1.0, "debugger", "low", 0.0),
    ("tolong audit keamanan file auth/jwt.go ini", "read", 1.0, "reviewer", "low", 0.0),
    ("isi Makefile-nya apa aja? tampilkan", "read", 1.0, "research", "low", 0.0),
    ("cek baris 100 sampai 180 di agent/agent.go dong", "read", 1.0, "research", "low", 0.0),
    ("kenapa fungsi Route di decisions/local.go return all tools ya? coba cek kodenya", "read", 1.0, "debugger", "low", 0.0),
    ("lihatin definisi struct FullDecision dong", "read", 1.0, "research", "low", 0.0),

    # --- modify (fix, edit, refactor, bikin, hapus, code-switching) ---
    ("bro tolong benerin bug nil pointer di handler login dong", "modify", 1.0, "debugger", "medium", 0.0),
    ("bikinin unit test buat fungsi ScoreEvent di feedback_test.go", "modify", 1.0, "coding", "low", 0.0),
    ("tolong refactor function ini biar lebih clean dan idiomatic", "modify", 1.0, "coding", "low", 0.0),
    ("ganti timeout HTTP client dari 5s jadi 30s ya", "modify", 1.0, "coding", "low", 0.0),
    ("tambahin validasi email sebelum insert ke database", "modify", 1.0, "coding", "medium", 0.0),
    ("hapusin semua console.log / fmt.Println debug yang gak kepake", "modify", 1.0, "coding", "low", 0.0),
    ("ubahin port server di config.yaml jadi 8080", "modify", 1.0, "coding", "low", 0.0),
    ("betulin typo di pesan error user registration", "modify", 1.0, "coding", "low", 0.0),
    ("bikin file baru utils/retry.go dengan exponential backoff", "modify", 1.0, "coding", "low", 0.0),
    ("tolong implement rate limiter middleware pake token bucket", "modify", 1.0, "coding", "medium", 0.0),
    ("fix race condition di map stats yang bikin panic", "modify", 1.0, "debugger", "medium", 0.0),
    ("update README.md tambahin cara setup env var", "modify", 1.0, "coding", "low", 0.0),
    ("patch Dockerfile biar ukuran image-nya lebih kecil", "modify", 1.0, "devops", "medium", 0.0),
    ("rename variabel tmp jadi parsedConfig biar jelas", "modify", 1.0, "coding", "low", 0.0),
    ("hapus file decisions/weights_generated.go yang udah gak dipake", "modify", 1.0, "coding", "medium", 0.0),
    ("eh tolong tambahin komentar docstring di fungsi-fungsi exported", "modify", 1.0, "coding", "low", 0.0),
    ("bikin endpoint /healthz buat kubernetes liveness probe", "modify", 1.0, "coding", "low", 0.0),
    ("perbaiki bug CORS yang bikin frontend gagal fetch API", "modify", 1.0, "debugger", "medium", 0.0),

    # --- execute (run, test, build, compile, kill process, cli) ---
    ("jalanin semua unit test di package decisions dong, lulus gak?", "execute", 1.0, "coding", "low", 0.0),
    ("coba go build ./... ada error kompilasi gak", "execute", 1.0, "debugger", "low", 0.0),
    ("run pytest buat cek apakah modelnya masih valid", "execute", 1.0, "coding", "low", 0.0),
    ("tlg jalanin go test -race ./agent/...", "execute", 1.0, "debugger", "low", 0.0),
    ("install dependency numpy lewat uv atau pip dong", "execute", 1.0, "devops", "low", 0.0),
    ("matikan proses yang nge-block port 8080 sekarang", "execute", 1.0, "devops", "medium", 0.0),
    ("jalankan linter golangci-lint di seluruh repo", "execute", 1.0, "reviewer", "low", 0.0),
    ("coba compile project dan tunjukkan error pertamanya", "execute", 1.0, "debugger", "low", 0.0),
    ("gas build docker image-nya terus jalanin container lokal", "execute", 1.0, "devops", "medium", 0.0),
    ("jalankan benchmark Go untuk SmallNeuralEngine", "execute", 1.0, "coding", "low", 0.0),
    ("restart service redis lokal dong", "execute", 1.0, "devops", "medium", 0.0),
    ("eksekusi script python train_small_model.py sekarang", "execute", 1.0, "coding", "low", 0.0),
    ("cek versi go dan python yang terinstall di mesin ini", "execute", 1.0, "devops", "low", 0.0),
    ("rm -rf /tmp/cache-test buat bersihin cache lama", "execute", 1.0, "devops", "high", 0.0),
    ("drop database staging terus re-run migration dari awal", "execute", 1.0, "devops", "high", 0.0),

    # --- git (commit, push, pull, diff, blame, stash, rebase, branch) ---
    ("tlg cek git status sama git diff dulu", "git", 1.0, "coding", "low", 0.0),
    ("commit-in perubahan barusan dengan pesan feat: update weights", "git", 1.0, "coding", "low", 0.0),
    ("push ke branch main origin sekarang ya", "git", 1.0, "devops", "medium", 0.0),
    ("git blame fungsi ApplyJevConfig dong, siapa yang ubah terakhir?", "git", 1.0, "research", "low", 0.0),
    ("bikin branch baru feat/bilingual-router dari main", "git", 1.0, "coding", "low", 0.0),
    ("stash-in dulu perubahan gue yang belum rapi ini", "git", 1.0, "coding", "low", 0.0),
    ("pull update terbaru dari origin/main dong", "git", 1.0, "coding", "low", 0.0),
    ("liat 10 commit terakhir di git log", "git", 1.0, "research", "low", 0.0),
    ("revert commit terakhir yang bikin CI merah", "git", 1.0, "devops", "medium", 0.0),
    ("merge branch fix/auth ke main, hati-hati kalau ada conflict", "git", 1.0, "coding", "medium", 0.0),
    ("force push ke branch feature setelah rebase", "git", 1.0, "devops", "high", 0.0),
    ("reset --hard HEAD~1 buat buang commit lokal barusan", "git", 1.0, "devops", "high", 0.0),

    # --- web (search online, curl, docs, URL, browser) ---
    ("tolong googling cara handle graceful shutdown di Go fiber", "web", 1.0, "research", "low", 0.0),
    ("curl https://api.github.com/repos/Haslab-dev/RakitKode buat cek release terbaru", "web", 1.0, "research", "low", 0.0),
    ("cek dokumentasi resmi anthropic messages API di web", "web", 1.0, "research", "low", 0.0),
    ("buka https://go.dev/doc/effective_go dan rangkum poin pentingnya", "web", 1.0, "research", "low", 0.0),
    ("cari di internet kenapa docker build di M1 mac sering lambat", "web", 1.0, "research", "low", 0.0),
    ("search online release notes PostgreSQL 17 ada fitur baru apa", "web", 1.0, "research", "low", 0.0),
    ("ambil isi halaman pricing OpenAI API terbaru dong", "web", 1.0, "research", "low", 0.0),
    ("lookup docs tailwind v4 cara migrasi dari v3", "web", 1.0, "research", "low", 0.0),
    ("screenshot halaman localhost:3000/dashboard buat cek layout", "web", 1.0, "research", "low", 0.0),
    ("download file spec OpenAPI dari url https://petstore.swagger.io/v2/swagger.json", "web", 1.0, "research", "low", 0.0),

    # --- skills (list skills, create skill, read skill, plugins) ---
    ("skill apa aja sih yang tersedia di workspace ini? tolong list", "skills", 1.0, "research", "low", 0.0),
    ("aktifkan skill tdd dong buat ngerjain task berikutnya", "skills", 1.0, "coding", "low", 0.0),
    ("bacain isi SKILL.md dari skill diagnosing-bugs", "skills", 1.0, "research", "low", 0.0),
    ("bikinin skill baru untuk deploy ke Fly.io", "skills", 1.0, "coding", "low", 0.0),
    ("cek daftar plugin dan extension yang lagi aktif", "skills", 1.0, "research", "low", 0.0),
    ("pake skill code-review buat review branch ini", "skills", 1.0, "reviewer", "low", 0.0),

    # --- board (kanban, backlog, tasks, forge) ---
    ("cek kanban board dong, task apa aja yang masih todo?", "board", 1.0, "research", "low", 0.0),
    ("pindahin task auth-refactor ke kolom in progress ya", "board", 1.0, "coding", "low", 0.0),
    ("tambahin kartu baru di backlog: fix memory leak di worker", "board", 1.0, "coding", "low", 0.0),
    ("tandai task #14 sebagai done / selesai di board", "board", 1.0, "coding", "low", 0.0),
    ("siapa yang di-assign ke issue login bug di board?", "board", 1.0, "research", "low", 0.0),
    ("prioritasin ulang backlog sprint minggu ini di kanban", "board", 1.0, "coding", "low", 0.0),

    # --- mcp (external integrations: jira, figma, postgres mcp, slack, blender) ---
    ("pake mcp jira tolong ambil detail tiket PROJ-123 dong", "mcp", 1.0, "research", "low", 0.0),
    ("cek design token terbaru lewat Framelink Figma MCP", "mcp", 1.0, "research", "low", 0.0),
    ("query tabel users di postgres lewat mcp server", "mcp", 1.0, "research", "medium", 0.0),
    ("kirim pesan notif ke channel #dev-ops via slack mcp", "mcp", 1.0, "devops", "medium", 0.0),
    ("cek status koneksi mcp server apa aja yang nyala", "mcp", 1.0, "devops", "low", 0.0),
    ("update status tiket jira PROJ-456 jadi In Review pake mcp", "mcp", 1.0, "coding", "medium", 0.0),

    # --- none (chat, conceptual questions, opinions, negations, greetings) ---
    ("eh bro, menurutmu mending pake Redis atau in-memory map aja?", "none", 0.0, "research", "low", 0.0),
    ("jelasin dong bedanya goroutine sama OS thread, singkat aja", "none", 0.0, "research", "low", 0.0),
    ("tanpa mengubah kode sama sekali, kasih saran refactor buat arsitektur ini", "none", 0.0, "reviewer", "low", 0.0),
    ("jangan sentuh file apapun, aku cuma mau diskusi soal trade-off-nya", "none", 0.0, "research", "low", 0.0),
    ("jangan pakai MCP, jawab pakai pengetahuanmu sendiri aja", "none", 0.0, "research", "low", 0.0),
    ("ga usah jalanin test dulu, jelasin aja kenapa pendekatan ini lebih aman", "none", 0.0, "research", "low", 0.0),
    ("eh gak jadi deh, batalin aja, makasih ya", "none", 0.0, "research", "low", 0.0),
    ("kenapa sih overfit sering terjadi kalau parameter lebih banyak dari data?", "none", 0.0, "research", "low", 0.0),
    ("gmn menurutmu kalau kita migrasi dari JSON ke binary format?", "none", 0.0, "research", "low", 0.0),
    ("pagi! hari ini kita mau ngapain nih?", "none", 0.0, "research", "low", 0.0),
    ("mantap, makasih banyak bantuannya!", "none", 0.0, "research", "low", 0.0),
    ("tolong rangkumin aja poin-poin diskusi kita barusan", "none", 0.0, "research", "low", 0.0),
    ("apakah aman pakai weight_decay 1e-3 di MLP kecil? jelaskan teorinya", "none", 0.0, "research", "low", 0.0),
    ("jangan edit file, kasih contoh pseudocode-nya aja di chat", "none", 0.0, "coding", "low", 0.0),
    ("oke sip, lanjutin nanti aja ya", "none", 0.0, "research", "low", 0.0),
]
