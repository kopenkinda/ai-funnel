import argparse
import hashlib
import json
import subprocess
import tempfile
import time
import uuid
from contextlib import contextmanager
from pathlib import Path
from urllib.parse import quote


def docker(*args, **kwargs):
    return subprocess.run(['docker', *args], check=True, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, **kwargs).stdout


@contextmanager
def scratch():
    name = 'funnel-rehearsal-' + uuid.uuid4().hex
    docker('volume', 'create', name)
    try:
        yield ('--network', 'none', '--mount', f'type=volume,src={name},dst=/app/data')
    finally:
        docker('volume', 'rm', name)


def request(container, path, payload=None, cookie=None):
    config = 'url = ' + json.dumps('http://127.0.0.1:4310' + path) + '\n'
    if cookie:
        config += 'cookie = ' + json.dumps(cookie) + '\n'
    elif path.startswith('/api/'):
        token = docker('exec', container, 'cat', '/app/data/admin-token').decode().strip()
        config += 'header = ' + json.dumps('Authorization: Bearer ' + token) + '\n'
    if payload is not None:
        config += 'header = "Content-Type: application/json"\ndata = ' + json.dumps(json.dumps(payload)) + '\n'
    return docker('exec', '-i', container, 'curl', '--noproxy', '*', '-fsS', '--max-time', '5',
                  '--config', '-', input=config.encode())


@contextmanager
def service(image, mount, fresh=False):
    flags = [] if fresh else ['-e', 'REQUIRE_EXISTING_STATE=true']
    container = docker('run', '-d', *mount, *flags, image).decode().strip()
    try:
        deadline = time.monotonic() + 45
        while True:
            try:
                if json.loads(request(container, '/healthz'))['status'] == 'ok':
                    break
            except subprocess.CalledProcessError:
                if docker('inspect', '-f', '{{.State.Running}}', container).strip() != b'true':
                    raise RuntimeError('Container exited during startup') from None
            if time.monotonic() >= deadline:
                raise RuntimeError('Readiness timed out')
            time.sleep(0.4)
        if b'<html' not in request(container, '/'):
            raise RuntimeError('Missing dashboard')
        yield container
        docker('stop', '-t', '120', container)
        if docker('inspect', '-f', '{{.State.ExitCode}}', container).strip() != b'0':
            raise RuntimeError('Unclean shutdown')
    finally:
        docker('rm', '-f', container)


def inventory(container, cookie):
    state = json.loads(request(container, '/api/state', cookie=cookie))
    connections = {item['id']: sorted(account['id'] for account in item.get('accounts') or [])
                   for item in state['connections'] or []}
    keys = {}
    for key in state['keys'] or []:
        config = {field: key.get(field) for field in (
            'name', 'enabled', 'archivedAt', 'expiresAt', 'grants', 'budgetMode', 'dailyLimit',
            'dailyTokenLimit', 'weeklyTokenLimit', 'monthlyTokenLimit', 'dailyCostLimitUSD',
            'weeklyCostLimitUSD', 'monthlyCostLimitUSD', 'maxRequestBodyMiB', 'hasHubKey')}
        config['autoReset'] = key.get('autoResetBudgetOnProviderQuota', False)
        path = '/api/keys/' + quote(key['id'], safe='') + '/budgets'
        budgets = json.loads(request(container, path, cookie=cookie))['budgets']
        fields = ('day', 'week', 'month', 'unresolvedLimits')
        if not all(field in budgets for field in fields):
            raise RuntimeError('Incompatible budget API; do not switch')
        keys[key['id']] = (config, *(budgets[field] for field in fields))
    return connections, keys


def seed(image, archive):
    with scratch() as mount:
        with service(image, mount, fresh=True) as container:
            if 'codex' not in inventory(container, None)[0]:
                request(container, '/api/connections', {'provider': 'codex', 'name': 'Codex'})
            request(container, '/api/keys', {'name': 'Cutover', 'dailyTokenLimit': 10000000,
                    'weeklyCostLimitUSD': 200, 'grants': [{'connectionId': 'codex'}]})
            cookie = docker('exec', container, 'sh', '-ec', '''
                printf '{"token":"%s"}' "$(cat /app/data/admin-token)" |
                curl --noproxy '*' -fsS -c - -o /dev/null -H 'Content-Type: application/json' \
                  --data-binary @- http://127.0.0.1:4310/api/session
            ''').decode().strip().splitlines()[-1].split('\t')
            if len(cookie) != 7:
                raise RuntimeError('Missing dashboard session')
            session = '='.join(cookie[-2:])
            baseline = inventory(container, session)
            if not baseline[1]:
                raise RuntimeError('Synthetic key missing')
        with archive.open('xb') as output:
            subprocess.run(['docker', 'run', '--rm', *mount, '--entrypoint', 'tar', image,
                            '-C', '/app/data', '-cf', '-', '.'], stdout=output, check=True)
        return session, baseline


def restore(image, archive, digest, session):
    with scratch() as mount, archive.open('rb') as source:
        if hashlib.file_digest(source, 'sha256').hexdigest() != digest:
            raise RuntimeError('Backup checksum mismatch')
        source.seek(0)
        docker('run', '--rm', '-i', *mount, '--entrypoint', 'tar', image,
               '-C', '/app/data', '-xf', '-', stdin=source)
        docker('run', '--rm', *mount, '--entrypoint', 'sh', image, '-ec',
               'cd /app/data; test -s master.key && test -s state.enc && test -s admin-token')
        with service(image, mount) as container:
            return inventory(container, session)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('previous')
    parser.add_argument('candidate')
    parser.add_argument('--backup', type=Path)
    parser.add_argument('--sha256')
    args = parser.parse_args()
    if bool(args.backup) != bool(args.sha256):
        parser.error('--backup and --sha256 must be supplied together')
    previous, candidate = [docker('image', 'inspect', '-f', '{{.Id}}', image).decode().strip()
                           for image in (args.previous, args.candidate)]
    print('Previous:', previous, 'Candidate:', candidate, flush=True)
    with tempfile.TemporaryDirectory() as folder:
        archive = args.backup or Path(folder) / 'data.tar'
        if args.backup:
            session, digest = None, args.sha256.lower()
            baseline = restore(previous, archive, digest, session)
        else:
            session, baseline = seed(previous, archive)
            with archive.open('rb') as source:
                digest = hashlib.file_digest(source, 'sha256').hexdigest()
        try:
            if restore(candidate, archive, digest, session) != baseline:
                raise RuntimeError('Candidate inventory or budget mismatch')
            print('Candidate OK:', len(baseline[0]), 'connections,', len(baseline[1]), 'keys')
        finally:
            if restore(previous, archive, digest, session) != baseline:
                raise RuntimeError('Rollback inventory or budget mismatch')
            print('Rollback OK')


if __name__ == '__main__':
    main()
