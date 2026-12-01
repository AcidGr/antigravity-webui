#!/usr/bin/env bash
set -euo pipefail

DRY_RUN="no"
if [ "${1:-}" = "--dry-run" ]; then
  DRY_RUN="yes"
fi

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [ "$DRY_RUN" != "yes" ]; then
  echo "[fix-summaries] Stopping agy-web so language_server flushes and closes..."
  "$DIR/start.sh" stop || true
  sleep 1
fi

python3 - "$DRY_RUN" << 'PY'
import os, shutil, sqlite3, sys, time

dry_run = (sys.argv[1] == "yes")
dst_dir = os.path.expanduser("~/.gemini/antigravity")
src_dir = os.path.expanduser("~/.gemini/antigravity-cli")
dst_pb = os.path.join(dst_dir, "agyhub_summaries_proto.pb")
src_pb = os.path.join(src_dir, "agyhub_summaries_proto.pb")
dst_conv_dir = os.path.join(dst_dir, "conversations")
src_conv_dir = os.path.join(src_dir, "conversations")
src_conv_bak = os.path.join(src_dir, "conversations.migrated-bak")

def encode_varint(val: int) -> bytes:
    out = bytearray()
    while True:
        b = val & 0x7f
        val >>= 7
        if val:
            out.append(b | 0x80)
        else:
            out.append(b)
            break
    return bytes(out)

def decode_varint(buf: bytes, i: int):
    val = 0
    shift = 0
    while True:
        b = buf[i]
        i += 1
        val |= (b & 0x7f) << shift
        if not (b & 0x80):
            return val, i
        shift += 7

def parse_fields(buf: bytes):
    i = 0
    out = []
    while i < len(buf):
        start = i
        tag, i = decode_varint(buf, i)
        fn = tag >> 3
        wt = tag & 7
        if wt == 0:
            v, i = decode_varint(buf, i)
            out.append((fn, wt, v, buf[start:i]))
        elif wt == 2:
            ln, i = decode_varint(buf, i)
            v = buf[i:i+ln]
            i += ln
            out.append((fn, wt, v, buf[start:i]))
        elif wt == 5:
            v = buf[i:i+4]
            i += 4
            out.append((fn, wt, v, buf[start:i]))
        elif wt == 1:
            v = buf[i:i+8]
            i += 8
            out.append((fn, wt, v, buf[start:i]))
        else:
            raise ValueError(f"Unsupported wire type {wt} at offset {start}")
    return out

def encode_ld(field_num: int, payload: bytes) -> bytes:
    return encode_varint((field_num << 3) | 2) + encode_varint(len(payload)) + payload

def strip_field_20(summary_bytes: bytes) -> tuple[bytes, bool]:
    fields = parse_fields(summary_bytes)
    had_20 = False
    rebuilt = bytearray()
    for fn, wt, _v, raw in fields:
        if fn == 20:
            had_20 = True
            continue
        rebuilt.extend(raw)
    return bytes(rebuilt), had_20

def extract_map_entry(entry_bytes: bytes):
    fields = parse_fields(entry_bytes)
    key = ""
    val = b""
    for fn, wt, v, _raw in fields:
        if fn == 1 and wt == 2:
            key = v.decode("utf-8", errors="ignore")
        elif fn == 2 and wt == 2:
            val = v
    return key, val

def extract_title_and_steps(summary_bytes: bytes):
    title = ""
    steps = 0
    has_20 = False
    for fn, wt, v, _raw in parse_fields(summary_bytes):
        if fn == 1 and wt == 2:
            title = v.decode("utf-8", errors="ignore")
        elif fn == 2 and wt == 0:
            steps = v
        elif fn == 20:
            has_20 = True
    return title, steps, has_20

# Real .db files actually present in /root/.gemini/antigravity/conversations/
existing_db_ids = {
    f[:-3] for f in os.listdir(dst_conv_dir) if f.endswith(".db")
}

# Load clean summaries from antigravity-cli/agyhub_summaries_proto.pb
cli_summaries = {}
if os.path.exists(src_pb):
    for fn, wt, v, _raw in parse_fields(open(src_pb, "rb").read()):
        if fn == 1 and wt == 2:
            k, val = extract_map_entry(v)
            if k and val:
                clean_val, _ = strip_field_20(val)
                cli_summaries[k] = clean_val

# Read current antigravity/agyhub_summaries_proto.pb
dst_data = open(dst_pb, "rb").read()
top_fields = parse_fields(dst_data)

rebuilt_top = bytearray()
fixed_from_cli = 0
stripped_only = 0
kept_as_is = 0
dropped_orphans = []
total_f1 = 0

for fn, wt, v, raw in top_fields:
    if fn == 1 and wt == 2:
        cid, cur_sum = extract_map_entry(v)
        # Drop ghost summaries whose .db file does not exist in antigravity/conversations/
        if cid not in existing_db_ids:
            dropped_orphans.append(cid)
            continue
        total_f1 += 1
        cur_title, cur_steps, cur_has_20 = extract_title_and_steps(cur_sum)
        if cur_has_20 or not cur_title:
            if cid in cli_summaries:
                cli_title, cli_steps, _ = extract_title_and_steps(cli_summaries[cid])
                if cur_has_20 or (not cur_title and cli_title and cli_steps >= cur_steps):
                    new_entry = encode_ld(1, cid.encode("utf-8")) + encode_ld(2, cli_summaries[cid])
                    rebuilt_top.extend(encode_ld(1, new_entry))
                    fixed_from_cli += 1
                    continue
            if cur_has_20:
                clean_sum, _ = strip_field_20(cur_sum)
                new_entry = encode_ld(1, cid.encode("utf-8")) + encode_ld(2, clean_sum)
                rebuilt_top.extend(encode_ld(1, new_entry))
                stripped_only += 1
                continue
        rebuilt_top.extend(raw)
        kept_as_is += 1
    else:
        rebuilt_top.extend(raw)

verify_fields = parse_fields(bytes(rebuilt_top))
remaining_20 = 0
titled_count = 0
for fn, wt, v, _raw in verify_fields:
    if fn == 1 and wt == 2:
        cid, s = extract_map_entry(v)
        t, _st, h20 = extract_title_and_steps(s)
        if h20:
            remaining_20 += 1
        if t:
            titled_count += 1

print(f"[fix-summaries] Kept real summaries: {total_f1} (restored from CLI: {fixed_from_cli}, stripped: {stripped_only}, kept as-is: {kept_as_is})")
print(f"[fix-summaries] Dropped ghost summaries (no .db file): {len(dropped_orphans)} {dropped_orphans}")
print(f"[fix-summaries] Verification: remaining field 20 = {remaining_20}, titled = {titled_count}/{total_f1}")
print(f"[fix-summaries] Will rename {src_conv_dir} -> {src_conv_bak} to prevent language_server from re-tagging them as CLI on startup")
assert remaining_20 == 0, "Expected 0 remaining field 20 entries!"

if dry_run:
    print("[fix-summaries] DRY RUN complete. No files modified.")
    sys.exit(0)

backup_dir = os.path.join(dst_dir, f"backup-proto-{time.strftime('%Y%m%d-%H%M%S')}")
os.makedirs(backup_dir, exist_ok=True)
shutil.copy2(dst_pb, os.path.join(backup_dir, "agyhub_summaries_proto.pb"))
print(f"[fix-summaries] Backed up original agyhub_summaries_proto.pb to {backup_dir}")

# Move duplicate CLI conversations dir aside (non-destructive backup!) so language_server
# does not scan ~/.gemini/antigravity-cli/conversations and overwrite our migrated entries with CORTEX_TRAJECTORY_SOURCE_CLI
if os.path.isdir(src_conv_dir):
    if os.path.exists(src_conv_bak):
        src_conv_bak = f"{src_conv_bak}-{time.strftime('%H%M%S')}"
    os.rename(src_conv_dir, src_conv_bak)
    print(f"[fix-summaries] Moved duplicate CLI conversations aside: {src_conv_dir} -> {src_conv_bak}")

tmp_pb = dst_pb + ".tmp"
with open(tmp_pb, "wb") as f:
    f.write(rebuilt_top)
os.chmod(tmp_pb, 0o600)
os.replace(tmp_pb, dst_pb)
print(f"[fix-summaries] Wrote fixed agyhub_summaries_proto.pb ({len(rebuilt_top)} bytes)")

db_path = os.path.join(dst_dir, "conversation_summaries.db")
if os.path.exists(db_path):
    conn = sqlite3.connect(db_path, timeout=15.0)
    conn.execute("UPDATE conversation_summaries SET source = '' WHERE source = 'CORTEX_TRAJECTORY_SOURCE_CLI'")
    for orphan in dropped_orphans:
        conn.execute("DELETE FROM conversation_summaries WHERE conversation_id = ?", (orphan,))
    conn.commit()
    conn.close()
    print("[fix-summaries] Cleaned SQLite cache (cleared CLI flags & removed ghost entries)")
PY

if [ "$DRY_RUN" != "yes" ]; then
  echo "[fix-summaries] Starting agy-web in background..."
  "$DIR/start.sh" bg
fi
