# Single-writer production cutover

This is a short maintenance window, not active/active. Never start two writers or two networked copies of the same credentials. Do not change codex-lb or use the IT deployment scripts, project, network or volume. These steps assume a local Linux Docker daemon, named volume at `/app/data`, file-based admin token, UID 10001 and port 4310. Stop if production differs. For Coolify use its existing controller, not a second Compose project.

## Before the window

1. Record the actual project, service, container ID, image ID, named volume, controller, proxy upstream and loopback binding. Retain the original deployment specification, secrets, origins, network aliases and restart policy privately. Freeze redeploys, automatic restarts by external controllers and dashboard edits. Pin both images locally; do not build or pull during the window.
2. Check Docker and backup filesystem space for both images, a full backup, a scratch restore and migration writes. Use a private encrypted backup destination outside the repository. Identify who can close **all** ingress including direct container clients. If active turns cannot drain, postpone.
3. Run the following with Python 3.11+ and trusted local images. The first run creates a synthetic key and dashboard session. The second uses an approved previous cold archive with an independently recorded checksum. No production volume is mounted. Every start uses a new isolated volume and `--network none`. A nonzero exit blocks deployment, including a budget API mismatch or a period boundary during comparison. Investigate rather than skipping checks.

```sh
python3 scripts/rehearse-cutover.py "$OLD_IMAGE" "$FUNNEL_IMAGE"
python3 scripts/rehearse-cutover.py "$OLD_IMAGE" "$FUNNEL_IMAGE" --backup "$ARCHIVE" --sha256 "$EXPECTED_SHA256"
```

4. For the repository Compose layout only, set `FUNNEL_IMAGE` to a unique verified local tag, `FUNNEL_VOLUME` to the exact existing name and `PROJECT` to the original project. Preserve `PUBLIC_URL` and all existing overrides. Validate the merged configuration privately; ensure the image ID still matches the rehearsal. Never run the overlay alone. For other layouts port the health check, stop grace period and `REQUIRE_EXISTING_STATE=true` to the existing service. The guard rejects missing state, not a wrong but populated volume.

```sh
dc() { docker compose -p "$PROJECT" -f compose.yaml -f compose.cutover.yaml "$@"; }
dc config -q
docker volume inspect "$FUNNEL_VOLUME" --format '{{.Name}}'
docker image inspect "$FUNNEL_IMAGE" --format '{{.Id}}'
```

## Drain and snapshot

Block new requests at the edge with 503 and Retry-After; disable upstream retries of paid POSTs. Wait for SSE, WebSocket turns and outstanding receipts to finish, then disconnect idle sockets. Record key IDs, grants, caps, used/reserved/unresolved amounts, accounts and quota reset times via the protected dashboard. Confirm no other writer. Set `CONTAINER` to the verified ID, `OLD_IMAGE` to its immutable image ID and `BACKUP` to a new absolute directory. Run in Bash with error handling enabled. Keep ingress closed on any error.

```bash
set -euo pipefail
umask 077
test "$(docker inspect -f '{{.Image}}' "$CONTAINER")" = "$OLD_IMAGE"
test "$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/app/data"}}{{.Name}}{{end}}{{end}}' "$CONTAINER")" = "${FUNNEL_VOLUME:?}"
docker volume inspect "$FUNNEL_VOLUME" >/dev/null
mkdir -m 700 -- "${BACKUP:?}"
docker stop -t 120 "$CONTAINER"
test "$(docker inspect -f '{{.State.ExitCode}}' "$CONTAINER")" = 0
writers=$(docker ps -q --filter "volume=$FUNNEL_VOLUME")
test -z "$writers"
docker run --rm --network none --mount "type=volume,src=$FUNNEL_VOLUME,dst=/app/data,readonly,volume-nocopy" \
  --entrypoint sh "$OLD_IMAGE" -ec 'cd /app/data; test -s master.key; test -s admin-token; test -s state.enc; exec tar -cf - .' > "$BACKUP/data.tar"
(cd "$BACKUP" && tar -tf data.tar >/dev/null && sha256sum data.tar > SHA256SUMS && sha256sum -c SHA256SUMS)
```

Keep the original volume untouched for rollback. Restore to a new **production** volume, separate from rehearsal volumes. Save the original name and the new mapping in the deployment record. With no approved prior rehearsal, run the archive rehearsal on this backup before proceeding; allow extra downtime.

```bash
ORIGINAL_VOLUME=$FUNNEL_VOLUME
FUNNEL_VOLUME="funnel-release-$(cat /proc/sys/kernel/random/uuid)"
export FUNNEL_VOLUME
docker volume create "$FUNNEL_VOLUME"
docker run --rm -i --network none --mount "type=volume,src=$FUNNEL_VOLUME,dst=/app/data" \
  --entrypoint tar "$FUNNEL_IMAGE" -C /app/data -xf - < "$BACKUP/data.tar"
dc config -q
dc up -d --no-build --pull never --no-deps --wait --wait-timeout 90 ai-funnel
```

## Acceptance and rollback

Keep provider egress blocked until the decision if possible: token refresh can invalidate old credentials even before client traffic resumes. Verify the running image and volume, loopback-only binding, `/healthz`, dashboard assets and existing session, account and key inventory, limits and counters against the drain snapshot. Check a granted client's model list without generating. Persist the verified image and **new volume** in the controller before reopening traffic. Re-enable egress, then ingress gradually. Watch 401/429/5xx, quota freshness, stream reconnects and unresolved reservations. Do not replay interrupted requests automatically.

Before any new writes or token refresh, stop the candidate, verify no writers, revert to the saved deployment with the exact old image and original volume, verify the same gates, then reopen ingress. If only the archive survives, verify its checksum and restore to another new volume with the old image. Never run the old binary on migrated data: budget epochs may be ignored. After new traffic or credential rotation, drain again, snapshot the new volume and reconcile usage, credentials and settings or fix forward. Blind rollback loses writes. Retain both volumes and backup securely through the agreed recovery window.
