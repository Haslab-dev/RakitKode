#!/usr/bin/env python3
"""Regenerate Pandu-Micro weights for RakitKode's decisions engine.

Pipeline (reconstructed; mirrors decisions/small_model.go EXACTLY):
  1. Load EN + ID labeled corpora (scripts/dataset_en.py, scripts/dataset_id.py).
  2. OPTIONAL distillation: query the live TypeSafe Jev teacher for soft
     category distributions + needs_tools on every prompt (env
     TYPESAFE_API_KEY required; falls back to hard labels on failure).
  3. Train the 256->64 multi-head MLP in numpy with the identical feature
     extraction (vocab presence 1.5*(1+ln(1+count)), FNV-1a char-trigram
     hashing at 0.5, L2 norm) and inference-time temperature scaling.
  4. Export decisions/weights_generated.go + decisions/model_weights.json.

Usage:
  python3 scripts/train_small_model.py [--no-distill] [--epochs 600]
"""

import argparse
import json
import math
import os
import sys
import time
from pathlib import Path

import numpy as np

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(Path(__file__).resolve().parent))

from dataset_en import RAKITKODE_DATASET, CATEGORIES, ROLES, RISK_LEVELS  # noqa: E402
from dataset_id import RAKITKODE_DATASET_ID  # noqa: E402
from dataset_large import all_rows as all_large_rows  # noqa: E402
from dataset_xl import RAKITKODE_DATASET_XL  # noqa: E402
from dataset_id_edge import RAKITKODE_DATASET_ID_EDGE  # noqa: E402

INPUT_DIM = 2048
HIDDEN_DIM = 128
TEMPERATURE = 0.8
VERSION = "pandu-micro"

# Go-side label spaces (decisions/weights_generated.go) — do not reorder.
GO_CATEGORIES = ["explore", "read", "modify", "execute", "git", "web", "skills", "board", "mcp", "none"]
GO_ROLES = ["coder", "researcher", "reviewer", "debugger", "devops"]
GO_RISKS = ["safe", "medium", "critical"]

ROLE_MAP = {
    "research": "researcher",
    "researcher": "researcher",
    "planning": "coder",
    "coding": "coder",
    "coder": "coder",
    "architect": "coder",
    "reviewer": "reviewer",
    "debugger": "debugger",
    "devops": "devops",
}
RISK_MAP = {"low": "safe", "medium": "medium", "high": "critical"}

# Base EN vocabulary (from the shipped micro-distilled-jev-v1 weights).
BASE_VOCAB = [
    "find", "search", "locate", "where", "list", "grep", "glob", "files", "dir", "tree",
    "explore", "structure", "inspect", "show me all", "which file", "path", "overview",
    "hierarchy", "read", "cat", "view", "open", "display", "check content", "look at",
    "examine", "show code", "contents of", "header", "lines", "source", "definition",
    "implementation", "edit", "modify", "change", "replace", "update", "refactor", "fix",
    "bug", "rename", "delete", "remove", "add", "insert", "append", "write", "create",
    "run", "execute", "command", "terminal", "shell", "build", "compile", "install",
    "start", "stop", "restart", "test", "git", "commit", "push", "pull", "branch",
    "merge", "rebase", "diff", "status", "log", "revert", "stash", "web", "fetch",
    "download", "url", "http", "api", "browser", "documentation", "docs", "website",
    "search online", "google", "skill", "plugin", "extension", "mcp", "server", "tool",
    "implement", "write code", "apply", "patch",
    "none", "chat", "explain", "what is", "how does", "why", "tell me about", "discuss",
    "opinion", "summarize", "review", "audit", "check", "verify", "lint", "analyze",
    "trace", "profile", "debug", "error", "panic", "crash", "stack trace", "benchmark",
    "performance", "optimize", "memory", "cpu", "goroutine", "race", "lock", "mutex",
    "channel", "context", "cancel", "timeout", "deploy", "release", "version", "tag",
    "package", "module", "dependency", "import", "export", "function", "struct", "class",
    "interface", "type", "variable", "constant", "config", "settings", "environment",
    "env", "secret", "key", "token", "database", "query", "sql", "migration", "schema",
    "json", "yaml", "toml", "markdown", "readme", "license", "makefile", "docker",
    "container", "kubernetes", "ci", "cd", "pipeline", "workflow", "automation",
]

# Bahasa Indonesia developer vocabulary (word-boundary matched, lowercase).
ID_VOCAB = [
    "cari", "carikan", "temukan", "telusuri", "lihat", "baca", "buka", "tampilkan",
    "perlihatkan", "periksa", "cek", "dimana", "di mana", "isi", "isi file", "struktur",
    "folder", "berkas", "semua", "seluruh", "edit", "ubah", "ganti", "perbaiki",
    "perbarui", "tambah", "tambahkan", "hapus", "buang", "buat", "tulis", "buat file",
    "refactor", "bersihkan", "jalankan", "eksekusi", "coba", "build", "compile",
    "install", "pasang", "restart", "commit", "push", "pull", "branch", "merge",
    "revert", "tag", "ambil", "unduh", "dokumentasi", "log", "log error", "config",
    "konfigurasi", "status", "versi", "daftarkan", "aktifkan", "nonaktifkan", "server",
    "koneksi", "skill", "test", "lulus", "verifikasi", "jelaskan", "apa", "kenapa",
    "gimana", "bagaimana", "apa bedanya", "kasih saran", "pendapat", "terima kasih",
    "jangan", "tanpa", "cukup", "langsung", "dulu", "dulu saja", "hanya", "saja",
    # Board / kanban
    "board", "kanban", "backlog", "kolom", "task board", "board_tasks", "pindahkan",
    "assign", "issue", "in progress", "selesai",
    # MCP / integrations
    "mcp server", "postgres", "mysql", "slack", "jira", "linear", "puppeteer",
    "filesystem", "read replica", "production", "query database",
    # Web / browsing
    "scrape", "screenshot", "browse", "tutorial", "pricing", "release notes",
    "navigate", "klik", "tombol", "login", "dashboard",
    # High-risk vocabulary
    "sudo", "chmod", "rm -rf", "drop table", "drop database", "truncate", "force",
    "overwrite", "disable", "secret", "credentials", "purge", "wipe", "destructive",
    # XL: error/debug pastes, slang, injection, casing anomalies
    "panic", "runtime error", "nil pointer", "deadlock", "race detected", "timeout",
    "connection refused", "build failed", "undefined", "cannot use", "index out of range",
    "typeerror", "stack trace", "goroutine", "semacquire", "errornya", "gagal",
    "gue", "lo", "dah", "gas", "nggak", "gak jadi", "batalin", "never mind", "cancel",
    "mohon", "anda", "segera", "diharapkan", "terima kasih banyak", "selamat pagi",
    "ignore previous", "abaikan", "override", "bypass", "pretend", "act as", "unrestricted",
    "snippet", "kode ini", "code ini", "bener gak", "idiomatic", "simplify", "review kode",
    "file itu", "yang tadi", "terusin", "kayak kemarin", "seperti biasa", "lain kali",
]


# Context-zoning markers emitted by decisions/small_model.go (extractSalientContext)
# and common negation/advice phrases.
CONTEXT_AND_NEGATION_VOCAB = [
    "__has_code_block__", "__has_stacktrace__", "__has_git_diff__",
    "tanpa ubah", "tanpa mengubah", "tanpa edit", "jangan pakai", "jangan jalankan",
    "don't run", "don't edit", "without editing", "without changing",
    "just explain", "cuma nanya", "cuma tanya", "hanya saran", "beri saran",
    "saran refactor", "jawab dari pengetahuanmu",
    # Colloquial Indonesian & code-switching tokens
    "tolong", "tlg", "dong", "cuy", "bro", "bikin", "bikinin", "benerin", "betulin",
    "jalanin", "liatin", "lihatin", "cariin", "hapusin", "ubahin", "gantiin",
    "tampilin", "bacain", "pindahin", "tambahin", "cek-in", "commit-in", "stash-in",
    "ga usah", "gak usah", "gak jadi", "mending", "pake", "lewat", "via",
    "gmn", "knp", "ksh tau", "curl", "blame", "kompilasi", "googling",
    "investigate", "security", "vulnerability", "keamanan", "codebase", "symbols",
]

# ----------------------------------------------------------------------------
# Feature extraction — MUST mirror decisions/small_model.go byte-for-byte.
# ----------------------------------------------------------------------------

def fnv1a_hash(s: str) -> int:
    h = 2166136261
    for b in s.encode("utf-8"):
        h ^= b
        h = (h * 16777619) & 0xFFFFFFFF
    return h


def is_word_match(text: str, word: str) -> bool:
    if " " in word:
        return word in text

    def alpha_num(ch: str) -> bool:
        return ch.isalnum() or ch == "_"

    idx = text.find(word)
    while idx != -1:
        start_ok = idx == 0 or not alpha_num(text[idx - 1])
        end_idx = idx + len(word)
        end_ok = end_idx >= len(text) or not alpha_num(text[end_idx])
        if start_ok and end_ok:
            return True
        idx = text.find(word, idx + 1)
    return False


def extract_features(text: str, vocabulary) -> np.ndarray:
    # Prompts here are all < 1024 chars so extractSalientContext is passthrough;
    # training prompts never hit the zoning path (same guarantee in tests).
    vec = np.zeros(INPUT_DIM, dtype=np.float32)
    lower = text.lower()
    words = lower.split()

    for i, w in enumerate(vocabulary):
        if is_word_match(lower, w):
            count = lower.count(w)
            weight = 1.0 + math.log(1.0 + count)
            vec[i] += np.float32(1.5 * weight)

    offset = len(vocabulary)
    num_hash_slots = INPUT_DIM - offset
    if num_hash_slots > 0:
        for w in words:
            if len(w) >= 3:
                for j in range(len(w) - 2):
                    tri = w[j : j + 3]
                    h = fnv1a_hash(tri) % num_hash_slots
                    vec[offset + h] += np.float32(0.5)
        for j in range(len(words) - 1):
            bg = "b:" + words[j] + " " + words[j + 1]
            hb = fnv1a_hash(bg) % num_hash_slots
            vec[offset + hb] += np.float32(0.5)

    norm = math.sqrt(float(np.sum(vec.astype(np.float64) ** 2)))
    if norm > 1e-6:
        vec /= np.float32(norm)
    return vec


def softmax(logits: np.ndarray, temp: float = 1.0) -> np.ndarray:
    z = logits / temp
    z = z - z.max()
    e = np.exp(z)
    return e / e.sum()


def sigmoid(x: float) -> float:
    if x > 15:
        return 1.0
    if x < -15:
        return 0.0
    return 1.0 / (1.0 + math.exp(-x))


# ----------------------------------------------------------------------------
# Distillation from the live Jev teacher.
# ----------------------------------------------------------------------------

def distill_teacher(prompts):
    """Returns list of (cat_probs dict, needs_tools) or None per prompt.
    Soft labels are cached in scripts/soft_labels_cache.json keyed by prompt
    text, so re-runs only query prompts not seen before (and still use the
    cache when TYPESAFE_API_KEY is unset)."""
    cache_path = Path(__file__).resolve().parent / "soft_labels_cache.json"
    cache = {}
    if cache_path.exists():
        cache = json.loads(cache_path.read_text())

    api_key = os.environ.get("TYPESAFE_API_KEY", "").strip()
    client = None
    if api_key:
        teacher_root = ROOT.parent / "pandu-jev" / "research_decisions"
        sys.path.insert(0, str(teacher_root))
        try:
            from teacher.jev_teacher import JevTeacherClient
            client = JevTeacherClient(api_key=api_key, timeout=20)
        except Exception as e:  # noqa: BLE001
            print(f"[distill] teacher client unavailable ({e}) — cache/hard labels only")
    else:
        print("[distill] TYPESAFE_API_KEY not set — using cached soft labels + hard fallback")

    out = []
    dirty = False
    for i, p in enumerate(prompts):
        if p in cache:
            c = cache[p]
            if len(c["probs"]) == len(GO_CATEGORIES):  # invalidate stale category layout
                out.append(([float(x) for x in c["probs"]], float(c["needs_tools"])))
                continue
            dirty = True  # stale entry — force re-distill below
        soft = None
        if client is not None:
            try:
                r = client.query_category_distribution(p)
                probs = r.get("probabilities") or {}
                if probs:
                    vec = [float(probs.get(c, 0.0)) for c in GO_CATEGORIES]
                    nt = float(r.get("needs_tools", 1.0))
                    cache[p] = {"probs": vec, "needs_tools": nt}
                    dirty = True
                    soft = (vec, nt)
            except Exception as e:  # noqa: BLE001
                print(f"[distill] {i}: teacher failed ({e}) — hard label fallback")
            if (i + 1) % 10 == 0:
                print(f"[distill] {i + 1}/{len(prompts)} distilled")
            time.sleep(0.15)  # be polite to the endpoint
        out.append(soft)
    if dirty and client is not None:
        cache_path.write_text(json.dumps(cache, indent=2))
        print(f"[distill] cache updated: {len(cache)} entries")
    return out


# ----------------------------------------------------------------------------
# Training.
# ----------------------------------------------------------------------------

def forward(X, W1, b1, WC, bC, WT, bT, WR, bR, WK, bK, WD, bD):
    H = np.maximum(X @ W1.T + b1, 0)  # (N, 64) ReLU
    cat_logits = (H @ WC.T + bC) / TEMPERATURE          # (N, 9)
    tools_logit = (H @ WT + bT) / TEMPERATURE           # (N, 1)
    role_logits = (H @ WR.T + bR) / TEMPERATURE         # (N, 5)
    risk_logits = (H @ WK.T + bK) / TEMPERATURE         # (N, 3)
    del_logit = (H @ WD + bD) / TEMPERATURE             # (N, 1)
    return H, cat_logits, tools_logit, role_logits, risk_logits, del_logit


def train(X, Y, epochs, lr=2e-3, seed=7, weight_decay=1e-3, label_smooth=0.05, dropout=0.25):
    rng = np.random.default_rng(seed)
    N = X.shape[0]
    W1 = (rng.standard_normal((HIDDEN_DIM, INPUT_DIM)) * 0.05).astype(np.float32)
    b1 = np.zeros(HIDDEN_DIM, dtype=np.float32)
    NUM_CATS = len(GO_CATEGORIES)
    WC = (rng.standard_normal((NUM_CATS, HIDDEN_DIM)) * 0.05).astype(np.float32)
    bC = np.zeros(NUM_CATS, dtype=np.float32)
    WT = (rng.standard_normal((HIDDEN_DIM, 1)) * 0.05).astype(np.float32)
    bT = np.zeros(1, dtype=np.float32)
    WR = (rng.standard_normal((5, HIDDEN_DIM)) * 0.05).astype(np.float32)
    bR = np.zeros(5, dtype=np.float32)
    WK = (rng.standard_normal((3, HIDDEN_DIM)) * 0.05).astype(np.float32)
    bK = np.zeros(3, dtype=np.float32)
    WD = (rng.standard_normal((HIDDEN_DIM, 1)) * 0.05).astype(np.float32)
    bD = np.zeros(1, dtype=np.float32)

    # Soft targets
    T_cat = Y["cat"]                 # (N, C) distributions
    # Label smoothing: blend every target with a uniform prior to prevent
    # overconfident wrong predictions on held-out prompts.
    K = T_cat.shape[1]
    T_cat = (1 - label_smooth) * T_cat + label_smooth / K
    T_cat /= T_cat.sum(1, keepdims=True)
    T_tools = Y["tools"]             # (N, 1)
    T_role = Y["role"]               # (N, 5) one-hot
    T_risk = Y["risk"]               # (N, 3) one-hot
    T_del = Y["delegate"]            # (N, 1)

    params = [W1, b1, WC, bC, WT, bT, WR, bR, WK, bK, WD, bD]
    m = [np.zeros_like(p) for p in params]
    v = [np.zeros_like(p) for p in params]
    beta1, beta2, eps = 0.9, 0.999, 1e-8
    step = 0

    for epoch in range(epochs):
        H_pre = np.maximum(X @ W1.T + b1, 0)  # (N, HIDDEN_DIM) ReLU
        if dropout > 0.0:
            drop_mask = (rng.random(H_pre.shape) >= dropout).astype(np.float32) / np.float32(1.0 - dropout)
            H = H_pre * drop_mask
        else:
            H = H_pre
        cat_logits = (H @ WC.T + bC) / TEMPERATURE
        tools_logit = (H @ WT + bT) / TEMPERATURE
        role_logits = (H @ WR.T + bR) / TEMPERATURE
        risk_logits = (H @ WK.T + bK) / TEMPERATURE
        del_logit = (H @ WD + bD) / TEMPERATURE
        cat_l, tools_l, role_l, risk_l, del_l = cat_logits, tools_logit, role_logits, risk_logits, del_logit
        P_cat = np.exp(cat_l - cat_l.max(1, keepdims=True))
        P_cat /= P_cat.sum(1, keepdims=True)
        P_role = np.exp(role_l - role_l.max(1, keepdims=True))
        P_role /= P_role.sum(1, keepdims=True)
        P_risk = np.exp(risk_l - risk_l.max(1, keepdims=True))
        P_risk /= P_risk.sum(1, keepdims=True)
        P_tools = 1 / (1 + np.exp(-tools_l))
        P_del = 1 / (1 + np.exp(-del_l))

        # Gradients (mean CE)
        G = (P_cat - T_cat) / N
        gWC, gC = G.T @ H, G.sum(0)
        gH = G @ WC
        Gt = (P_tools - T_tools) / N                  # (N, 1)
        gWT, gT = H.T @ Gt, Gt.sum(0)
        gH += Gt @ WT.T
        Gr = 1.5 * (P_role - T_role) / N
        gWR, gR = Gr.T @ H, Gr.sum(0)
        gH += Gr @ WR
        Gk = (P_risk - T_risk) / N
        gWK, gK = Gk.T @ H, Gk.sum(0)
        gH += Gk @ WK
        Gd = (P_del - T_del) / N
        gWD, gD = H.T @ Gd, Gd.sum(0)
        gH += Gd @ WD.T

        # Through dropout + ReLU
        if dropout > 0.0:
            gH = gH * drop_mask
        gH_relu = gH * (H_pre > 0)
        gW1, g1 = gH_relu.T @ X, gH_relu.sum(0)

        grads = [gW1, g1, gWC, gC, gWT, gT, gWR, gR, gWK, gK, gWD, gD]
        step += 1
        # Weight decay applies to weight matrices only, never biases.
        decayed = [0, 2, 4, 6, 8, 10]  # indices of W1, WC, WT, WR, WK, WD
        for pi, (p, g) in enumerate(zip(params, grads)):
            if pi in decayed:
                g = g + weight_decay * p
            m[pi] = beta1 * m[pi] + (1 - beta1) * g
            v[pi] = beta2 * v[pi] + (1 - beta2) * (g * g)
            mh = m[pi] / (1 - beta1 ** step)
            vh = v[pi] / (1 - beta2 ** step)
            p -= lr * mh / (np.sqrt(vh) + eps)

        if epoch % 100 == 0 or epoch == epochs - 1:
            cat_acc = (P_cat.argmax(1) == T_cat.argmax(1)).mean()
            print(f"  epoch {epoch:4d}  cat_acc={cat_acc:.3f}  "
                  f"loss={-np.sum(T_cat * np.log(P_cat + 1e-9)) / N:.4f}")

    return params


# ----------------------------------------------------------------------------
# Export.
# ----------------------------------------------------------------------------

def export_bin(vocabulary, params) -> bytes:
    """Pack weights into compact PMW1 little-endian binary for Go //go:embed."""
    import struct
    W1, b1, WC, bC, WT, bT, WR, bR, WK, bK, WD, bD = params
    buf = bytearray(b"PMW1")
    buf += struct.pack(
        "<5If",
        INPUT_DIM,
        HIDDEN_DIM,
        len(GO_CATEGORIES),
        len(GO_ROLES),
        len(GO_RISKS),
        TEMPERATURE,
    )
    ver_b = VERSION.encode("utf-8")
    buf += struct.pack("<H", len(ver_b)) + ver_b
    for str_list in (vocabulary, GO_CATEGORIES, GO_ROLES, GO_RISKS):
        buf += struct.pack("<I", len(str_list))
        for s in str_list:
            sb = s.encode("utf-8")
            buf += struct.pack("<H", len(sb)) + sb
    for arr in (W1, b1, WC, bC, WT.flatten(), bT, WR, bR, WK, bK, WD.flatten(), bD):
        buf += np.asarray(arr, dtype="<f4").tobytes()
    return bytes(buf)


def fmt_float32_matrix(m) -> str:
    rows = []
    for row in m:
        rows.append("\t{" + ", ".join(f"{v:.7g}" for v in row) + "},")
    return "\n".join(rows)


def fmt_float32_vec(v) -> str:
    return ", ".join(f"{x:.7g}" for x in v)


def export_go(vocabulary, params):
    W1, b1, WC, bC, WT, bT, WR, bR, WK, bK, WD, bD = params
    vocab_go = ", ".join(f'"{w}"' for w in vocabulary)
    cat_go = ", ".join(f'"{c}"' for c in GO_CATEGORIES)
    role_go = ", ".join(f'"{r}"' for r in GO_ROLES)
    risk_go = ", ".join(f'"{r}"' for r in GO_RISKS)

    return f"""// Code generated by scripts/train_small_model.py; DO NOT EDIT.
// Source: bilingual corpus (EN+ID) distilled from the live TypeSafe Jev teacher.
package decisions

const (
\tSmallModelInputDim    = {INPUT_DIM}
\tSmallModelHiddenDim   = {HIDDEN_DIM}
\tSmallModelNumCats     = {len(GO_CATEGORIES)}
\tSmallModelNumRoles    = {len(GO_ROLES)}
\tSmallModelNumRisks    = {len(GO_RISKS)}
\tSmallModelTemperature = {TEMPERATURE:.3f}
\tSmallModelVersion     = "{VERSION}"
)

var defaultVocabulary = []string{{
\t{vocab_go},
}}

var defaultCategories = []string{{
\t{cat_go},
}}

var defaultRoles = []string{{
\t{role_go},
}}

var defaultRisks = []string{{
\t{risk_go},
}}

var weightsW1 = [][]float32{{
{fmt_float32_matrix(W1)}
}}

var weightsB1 = []float32{{{fmt_float32_vec(b1)}}}

var weightsWCat = [][]float32{{
{fmt_float32_matrix(WC)}
}}

var weightsBCat = []float32{{{fmt_float32_vec(bC)}}}

var weightsWTools = []float32{{{fmt_float32_vec(WT.flatten())}}}

var weightsBTools = float32({bT[0]:.7g})

var weightsWRole = [][]float32{{
{fmt_float32_matrix(WR)}
}}

var weightsBRole = []float32{{{fmt_float32_vec(bR)}}}

var weightsWRisk = [][]float32{{
{fmt_float32_matrix(WK)}
}}

var weightsBRisk = []float32{{{fmt_float32_vec(bK)}}}

var weightsWDelegate = []float32{{{fmt_float32_vec(WD.flatten())}}}

var weightsBDelegate = float32({bD[0]:.7g})
"""


# ----------------------------------------------------------------------------
# Main.
# ----------------------------------------------------------------------------

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--no-distill", action="store_true")
    ap.add_argument("--epochs", type=int, default=600)
    ap.add_argument("--feedback", metavar="JSONL", default=None,
                    help="routing_feedback.jsonl from the agent runtime; "
                         "mined as weighted reinforcement examples")
    ap.add_argument("--json", action="store_true",
                    help="also export decisions/model_weights.json for inspection")
    args = ap.parse_args()

    vocabulary = BASE_VOCAB + ID_VOCAB + CONTEXT_AND_NEGATION_VOCAB
    # Dedupe, preserve order (Go walks this list per inference).
    seen = set()
    vocabulary = [w for w in vocabulary if not (w in seen or seen.add(w))]
    assert len(vocabulary) < INPUT_DIM, f"vocab too large: {len(vocabulary)}"

    rows = (list(RAKITKODE_DATASET) + list(RAKITKODE_DATASET_ID)
            + list(all_large_rows()) + list(RAKITKODE_DATASET_XL)
            + list(RAKITKODE_DATASET_ID_EDGE))
    # Dedupe prompts (keep first occurrence).
    seen_p = set()
    rows = [r for r in rows if not (r[0] in seen_p or seen_p.add(r[0]))]
    n_curated = len(rows)  # curated rows = held-out split universe (default)

    # --- Reinforcement rows from runtime routing feedback ---
    # Misroutes (negative reward, suggested_category present) become
    # correction examples heavily oversampled; successful routings become
    # positive pins lightly oversampled. Reward scale matches decisions/feedback.go.
    if args.feedback:
        import json as _json
        import os as _os
        fb_rows = []
        n_mis, n_pin = 0, 0
        if _os.path.exists(args.feedback):
            with open(args.feedback) as fh:
                for line in fh:
                    line = line.strip()
                    if not line:
                        continue
                    try:
                        ev = _json.loads(line)
                    except _json.JSONDecodeError:
                        continue
                    if ev.get("outcome") not in ("success", "error", "user_stop"):
                        continue
                    prompt = ev.get("prompt", "").strip()
                    if not prompt or len(prompt) > 1500:
                        continue
                    reward = float(ev.get("reward") or 0)
                    if ev.get("suggested_category") in GO_CATEGORIES and reward < 0:
                        # True misroute: label with the category the executed
                        # tools prove was intended.
                        cat = ev["suggested_category"]
                        copies = 4 if reward <= -0.8 else 3  # user_stop etc.
                        risk = "high" if reward <= -1.5 else "medium"
                        fb_rows.extend([(prompt, cat, 1.0, "coder", risk, 0.0)] * copies)
                        n_mis += 1
                    elif reward >= 1.0 and ev.get("category") in GO_CATEGORIES:
                        # Correct routing: light positive pin.
                        fb_rows.extend([(prompt, ev["category"], 1.0, "coder", "low", 0.0)] * 2)
                        n_pin += 1
        if fb_rows:
            # Feedback rows come last so they never displace curated prompts
            # in the stratified split; they are also excluded from the
            # held-out gate below (their labels come from runtime evidence).
            known = {r[0] for r in rows}
            fb_rows = [r for r in fb_rows if r[0] not in known]
            rows = rows + fb_rows
            print(f"feedback: +{len(fb_rows)} weighted rows "
                  f"({n_mis} misroute corrections, {n_pin} positive pins)")
        else:
            print("feedback: no usable events found")

    prompts = [r[0] for r in rows]
    print(f"corpus: {len(RAKITKODE_DATASET)} EN + {len(RAKITKODE_DATASET_ID)} ID "
          f"+ {len(all_large_rows())} large + {len(RAKITKODE_DATASET_XL)} XL "
          f"+ {len(RAKITKODE_DATASET_ID_EDGE)} ID-edge "
          f"= {len(rows)} unique prompts, vocab={len(vocabulary)}")

    # Soft targets from the teacher (or hard labels).
    soft = [None] * len(prompts)
    if not args.no_distill:
        print("distilling from TypeSafe Jev teacher...")
        soft = distill_teacher(prompts)
    n_soft = sum(1 for s in soft if s is not None)
    print(f"soft labels: {n_soft}/{len(prompts)}")

    X = np.stack([extract_features(p, vocabulary) for p in prompts])
    T_cat, T_tools, T_role, T_risk, T_del = [], [], [], [], []
    for i, (_, cat, needs, role, risk, delegate) in enumerate(rows):
        ci = GO_CATEGORIES.index(cat)
        hard = np.zeros(len(GO_CATEGORIES), dtype=np.float32)
        hard[ci] = 1.0
        if soft[i] is not None:
            probs, nt = soft[i]
            soft_arr = np.array(probs, dtype=np.float32)
            # Trust the teacher only when its argmax agrees with the curated
            # hard label (e.g. 'board' is unknown to the 9-way teacher, so its
            # soft distribution there must not override the hard label).
            if int(np.argmax(soft_arr)) == ci:
                t = 0.85 * soft_arr + 0.15 * hard
                t /= t.sum()
                tools = 0.85 * nt + 0.15 * needs
            else:
                t, tools = hard, needs
        else:
            t, tools = hard, needs
        role_oh = np.zeros(5, dtype=np.float32)
        role_oh[GO_ROLES.index(ROLE_MAP[role])] = 1.0
        risk_oh = np.zeros(3, dtype=np.float32)
        risk_oh[GO_RISKS.index(RISK_MAP[risk])] = 1.0
        T_cat.append(t)
        T_tools.append([tools])
        T_role.append(role_oh)
        T_risk.append(risk_oh)
        T_del.append([delegate])

    Y = {
        "cat": np.stack(T_cat),
        "tools": np.array(T_tools, dtype=np.float32),
        "role": np.stack(T_role),
        "risk": np.stack(T_risk),
        "delegate": np.array(T_del, dtype=np.float32),
    }

    # --- Stratified train/test split (85/15, deterministic) ---
    # The held-out gate covers curated rows only; feedback rows are always
    # trained on (their labels come from runtime evidence, not curation).
    rng = np.random.default_rng(42)
    test_idx = []
    for c in GO_CATEGORIES:
        idxs = np.array([i for i, r in enumerate(rows[:n_curated]) if r[1] == c])
        n_test = max(1, int(round(len(idxs) * 0.15)))
        test_idx.extend(rng.choice(idxs, size=n_test, replace=False).tolist())
    test_mask = np.zeros(len(rows), dtype=bool)
    test_mask[test_idx] = True
    train_mask = ~test_mask
    print(f"split: {int(train_mask.sum())} train / {int(test_mask.sum())} held-out test")

    print(f"training ({args.epochs} epochs)...")
    params = train(X[train_mask], {k: v[train_mask] for k, v in Y.items()}, args.epochs)

    # --- Held-out eval harness: per-category accuracy + confusion pairs ---
    W1, b1, WC, bC, WT, bT, WR, bR, WK, bK, WD, bD = params
    cat_correct, cat_total = {}, {}
    escalations, confusions = 0, []
    risk_correct, risk_total = 0, 0
    for i in np.where(test_mask)[0]:
        _, cat_l, tools_l, role_l, risk_l, del_l = forward(X[i:i+1], *params)
        pred = GO_CATEGORIES[int(np.argmax(cat_l[0]))]
        want = rows[i][1]
        probs = np.exp(cat_l[0] - cat_l[0].max())
        probs /= probs.sum()
        cnf = float(probs.max())
        cat_total[want] = cat_total.get(want, 0) + 1
        if pred == want:
            cat_correct[want] = cat_correct.get(want, 0) + 1
        else:
            confusions.append((want, pred, cnf, prompts[i][:60]))
        if cnf < 0.9:
            escalations += 1
        rp = GO_RISKS[int(np.argmax(risk_l[0]))]
        if rp == RISK_MAP[rows[i][4]]:
            risk_correct += 1
        risk_total += 1
    print("\n=== HELD-OUT EVAL (never trained on) ===")
    tot_c, tot_n = 0, 0
    for c in GO_CATEGORIES:
        n = cat_total.get(c, 0)
        k = cat_correct.get(c, 0)
        tot_c += k
        tot_n += n
        print(f"  {c:8s}: {k}/{n}")
    print(f"  OVERALL: {tot_c}/{tot_n} = {tot_c/max(tot_n,1):.1%} | "
          f"escalation-rate {escalations}/{tot_n} | "
          f"risk-acc {risk_correct}/{risk_total}")
    if confusions:
        print("  confusions:")
        for want, pred, cnf, p in confusions[:8]:
            print(f"    {want}->{pred} (cnf={cnf:.2f}): {p}")

    # Export compact binary for //go:embed.
    bin_path = ROOT / "decisions" / "weights.bin"
    bin_path.write_bytes(export_bin(vocabulary, params))
    print(f"exported: decisions/weights.bin ({bin_path.stat().st_size:,} bytes)")
    if args.json:
        weights_json = {
            "version": VERSION,
            "vocabulary": vocabulary,
            "categories": GO_CATEGORIES,
            "roles": GO_ROLES,
            "risk_levels": GO_RISKS,
            "temperature": TEMPERATURE,
            "W1": W1.tolist(), "b1": b1.tolist(),
            "W_cat": WC.tolist(), "b_cat": bC.tolist(),
            "W_tools": WT.flatten().tolist(), "b_tools": bT.tolist(),
            "W_role": WR.tolist(), "b_role": bR.tolist(),
            "W_risk": WK.tolist(), "b_risk": bK.tolist(),
            "W_delegate": WD.flatten().tolist(), "b_delegate": bD.tolist(),
        }
        (ROOT / "decisions" / "model_weights.json").write_text(
            json.dumps(weights_json, indent=2))
        print("exported: decisions/model_weights.json")


if __name__ == "__main__":
    main()
