#!/usr/bin/env python3
"""shard-compare.py — run the same commands with two furrow binaries on two
copies of one board, and compare what they print and what they leave on disk,
byte for byte, after every command. check.sh and CI do not call it: run it by
hand after a change that must not move a byte (a refactor of how shards are
read, written or checked), or to list every byte a change does move.

Usage: python3 scripts/shard-compare.py <before> <after> <board> [<work>]
  before, after  two built furrow binaries: A, the base, and B, the change
  board          a .furrow directory to copy, layout v13 or v14. It is never
                 written: each binary gets a copy of its own under <work>.
  work           where the copies and the log go (default: a new temporary
                 directory). <work>/compare.log holds each command, both exit
                 codes, the verdict, and both outputs where they differ (of a
                 JSON list, the rows one side has and the other has not).

Exit 0: the two binaries did the same at every step. Exit 1: they did not, and
the summary names the steps; the log has both sides of each. After a step that
left the two boards different, B's board is made a copy of A's, so each
difference is reported at the step that made it and the next step starts both
from one board.

No user-level config is read (XDG_CONFIG_HOME is an empty directory), and each
binary is pointed at its copy with FURROW_DIR. About 7 to 12 minutes for a
board of 1,800 tasks and 1,600 archived ones, most of it the walk of every file
after each command.

Both commands of a pair start at the top of the same second, so the stamps they
write are the same; a stamp written during the run is masked where a pair still
crossed a second (or a minute, for the stamp of a body record). Ids that a
command mints are random, so B's are mapped onto A's before comparing, and a
JSON list then sorted by id is compared as a set of rows.

The commands pick their tasks and epics from the board (the first ready task, a
backlog task nothing waits on, an epic with no member, ...). On a board that has
no such record a step is skipped and the summary names it; on another board some
steps are refused by the board's own rules, and a refusal is compared like any
other answer. Then the shards are damaged by hand, the same way on both copies:
a shard copied, renamed, named .json, without its id, with an id that names a
path, without the keys of its lists, with an estimate outside the scale, with an
unknown key, unreadable, not JSON, a body named .md, and a board without its
meta.json.

The script was written for t-4872 (one implementation of the shards of both
kinds: 177 commands, no byte moved) and moved here by t-z4b1.
"""
import calendar
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import threading
import time

if len(sys.argv) not in (4, 5):
    sys.exit(__doc__.split('\n\n')[1])
BIN = {'A': os.path.abspath(sys.argv[1]), 'B': os.path.abspath(sys.argv[2])}
SRC = os.path.abspath(sys.argv[3])
WORK = os.path.abspath(sys.argv[4]) if len(sys.argv) == 5 else tempfile.mkdtemp(prefix='shard-compare-')
for side, path in BIN.items():
    if not os.access(path, os.X_OK):
        sys.exit(f'{side}: {path} is not an executable')
if not os.path.isfile(os.path.join(SRC, 'meta.json')):
    sys.exit(f'{SRC} is not a .furrow directory (no meta.json)')
ROOT = {'A': f'{WORK}/A', 'B': f'{WORK}/B'}
XDG = f'{WORK}/xdg'
os.makedirs(XDG, exist_ok=True)
LOG = open(f'{WORK}/compare.log', 'w')
STAMP = re.compile(rb'\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z')
MINUTE = re.compile(rb'\d{4}-\d{2}-\d{2} \d{2}:\d{2}(?!:)')  # a body record's stamp
T0 = time.time()

idmap = {}          # B's minted id -> A's
results = []        # (kind, label, verdict, exit code or file count)


def log(*a):
    print(*a, file=LOG, flush=True)


def fresh(src=SRC):
    _read.clear()
    for side in 'AB':
        unlock(ROOT[side])
        shutil.rmtree(ROOT[side], ignore_errors=True)
        os.makedirs(ROOT[side])
        shutil.copytree(src, ROOT[side] + '/.furrow')


def unlock(root):
    """give back the read permission a step took away, so the copy can go"""
    for d, _, names in os.walk(root):
        for n in names:
            p = os.path.join(d, n)
            if not os.access(p, os.R_OK):
                os.chmod(p, 0o644)


def env(side):
    e = dict(os.environ)
    e['XDG_CONFIG_HOME'] = XDG
    e['FURROW_DIR'] = ROOT[side] + '/.furrow'
    e.pop('FURROW_EDITOR', None)
    return e


def run_pair(args, stdin=None):
    out = {}
    # the top of a second, so both stamp the same whole second
    now = time.time()
    time.sleep(1.0 - (now % 1.0) + 0.01)

    def go(side):
        p = subprocess.run([BIN[side]] + args, cwd=ROOT[side], env=env(side),
                           input=stdin, capture_output=True)
        root = ROOT[side].encode()
        out[side] = (p.returncode, p.stdout.replace(root, b'<ROOT>'), p.stderr.replace(root, b'<ROOT>'))
    ts = [threading.Thread(target=go, args=(s,)) for s in 'AB']
    [t.start() for t in ts]
    [t.join() for t in ts]
    return out


def mask(data, side):
    """the stamps written during this run, and B's minted ids"""
    if side == 'B':
        for b, a in idmap.items():
            data = data.replace(b.encode(), a.encode())

    def sub(fmt, token):
        def f(m):
            try:
                parsed = time.strptime(m.group(0).decode(), fmt)
            except ValueError:
                return m.group(0)
            # a stamp ending in Z is UTC; a body record's is local time
            t = calendar.timegm(parsed) if fmt.endswith('Z') else time.mktime(parsed)
            return token if T0 - 120 <= t <= time.time() + 120 else m.group(0)
        return f
    data = STAMP.sub(sub('%Y-%m-%dT%H:%M:%SZ', b'<NOW>'), data)
    return MINUTE.sub(sub('%Y-%m-%d %H:%M', b'<MINUTE>'), data)


def ids_in(text):
    try:
        v = json.loads(text)
    except Exception:
        return []
    found = []

    def walk(x):
        if isinstance(x, dict):
            if isinstance(x.get('id'), str):
                found.append(x['id'])
            for y in x.values():
                walk(y)
        elif isinstance(x, list):
            for y in x:
                walk(y)
    walk(v)
    return found


def rows(text):
    """the rows of a JSON list, each as its own text, in an order of their own"""
    try:
        v = json.loads(text)
    except Exception:
        return None
    if not isinstance(v, list):
        return None
    return sorted(json.dumps(x, ensure_ascii=False) for x in v)


def cmd(args, stdin=None, mint=False):
    """one command on both copies; a step whose pick the board lacks is skipped"""
    label = 'furrow ' + ' '.join(str(a) for a in args)
    if any(a is None for a in args):
        results.append(('skip', label, 'skipped', None))
        log(f'--- {label}\n    skipped: the board has no record to pick for it')
        return None
    r = run_pair(args, stdin.encode() if stdin is not None else None)
    a, b = r['A'], r['B']
    if mint:
        ia, ib = ids_in(a[1]), ids_in(b[1])
        for x, y in zip(ia, ib):
            if x != y and len(x) == len(y):
                idmap[y] = x
    ma, mb = (a[0], mask(a[1], 'A'), mask(a[2], 'A')), (b[0], mask(b[1], 'B'), mask(b[2], 'B'))
    if a == b:
        verdict = 'same'
    elif ma == mb:
        verdict = 'same (minted ids mapped)' if mint or idmap else 'same (stamps of the run masked)'
    elif (idmap and ma[0] == mb[0] and sorted(ma[2].splitlines()) == sorted(mb[2].splitlines())
          and (ma[1] == mb[1] or rows(ma[1]) is not None and rows(ma[1]) == rows(mb[1]))):
        # a list that is sorted by id holds a minted id at another place, and
        # so do the notes on stderr that name one task each
        verdict = 'same rows (minted ids mapped; the rows are in the order of the ids, which are random)'
    else:
        verdict = 'DIFF'
    results.append(('cmd', label, verdict, a[0]))
    log(f'--- {label}\n    exit A={a[0]} B={b[0]}  {verdict}')
    if verdict == 'DIFF':
        ra, rb = rows(ma[1]), rows(mb[1])
        if ra is not None and rb is not None and ma[1] != mb[1]:
            # a JSON list: the rows one side has and the other has not
            for side, mine, other in (('A', ra, rb), ('B', rb, ra)):
                theirs = set(other)
                only = [r for r in mine if r not in theirs]
                log(f'    {side} stdout: {len(mine)} rows, {len(only)} not in the other:')
                for r in only[:40]:
                    log('      ', r[:1000])
        for side, (_, out, err) in (('A', ma), ('B', mb)):
            if ra is None or rb is None:
                log(f'    {side} stdout:', out[:3000].decode(errors='replace'))
            log(f'    {side} stderr:', err[:3000].decode(errors='replace'))
    else:
        log('    stdout:', a[1][:300].decode(errors='replace').replace('\n', '\n            '))
        if a[2]:
            log('    stderr:', a[2][:600].decode(errors='replace').replace('\n', '\n            '))
    tree(label)
    return r


def files(side):
    out = {}
    root = ROOT[side] + '/.furrow'
    for d, _, names in os.walk(root):
        for n in names:
            p = os.path.join(d, n)
            out[os.path.relpath(p, root)] = p
    return out


_read = {}


def content(path):
    """the file's bytes, read again only when its stat moved"""
    st = os.stat(path)
    key = (st.st_mtime_ns, st.st_size, st.st_ino, stat.S_IMODE(st.st_mode))
    hit = _read.get(path)
    if hit and hit[0] == key:
        return hit[1]
    try:
        data = open(path, 'rb').read()
    except PermissionError:
        data = b'<unreadable, mode %o>' % stat.S_IMODE(st.st_mode)
    _read[path] = (key, data)
    return data


def tree(label):
    """every file of the two boards, byte for byte"""
    fa, fb = files('A'), files('B')
    for gone in set(_read) - set(fa.values()) - set(fb.values()):
        del _read[gone]
    fb_mapped = {}
    for rel, p in fb.items():
        for bid, aid in idmap.items():
            rel = rel.replace(bid, aid)
        fb_mapped[rel] = p
    only_a = sorted(set(fa) - set(fb_mapped))
    only_b = sorted(set(fb_mapped) - set(fa))
    masked = 0
    diff = []
    for rel in sorted(set(fa) & set(fb_mapped)):
        da = content(fa[rel])
        db = content(fb_mapped[rel])
        if da == db:
            continue
        if mask(da, 'A') == mask(db, 'B'):
            masked += 1
        else:
            diff.append(rel)
    if only_a or only_b or diff:
        verdict = 'DIFF'
    elif masked:
        verdict = f'same ({masked} file(s) after mapping minted ids or masking the run\'s stamps)'
    else:
        verdict = 'same'
    results.append(('tree', label, verdict, len(fa)))
    log(f'    tree: {len(fa)} files, {verdict}')
    for rel in only_a[:10]:
        log('      only in A:', rel)
    for rel in only_b[:10]:
        log('      only in B:', rel)
    for rel in diff[:10]:
        log('      differs:', rel)
        log('        A:', content(fa[rel])[:1500].decode(errors='replace'))
        log('        B:', content(fb_mapped[rel])[:1500].decode(errors='replace'))
    if verdict == 'DIFF':
        resync()


def resync():
    """B's board becomes a copy of A's, so the next step starts both from one
    board: a difference is reported once, at the step that made it"""
    a, b = ROOT['A'] + '/.furrow', ROOT['B'] + '/.furrow'
    hidden = {}
    for d, _, names in os.walk(a):
        for n in names:
            path = os.path.join(d, n)
            if not os.access(path, os.R_OK):
                hidden[os.path.relpath(path, a)] = stat.S_IMODE(os.stat(path).st_mode)
                os.chmod(path, 0o644)
    unlock(ROOT['B'])
    shutil.rmtree(b)
    shutil.copytree(a, b)
    for rel, mode in hidden.items():
        os.chmod(os.path.join(a, rel), mode)
        os.chmod(os.path.join(b, rel), mode)
    for path in [p for p in _read if p.startswith(ROOT['B'] + '/')]:
        del _read[path]
    log('    B is made a copy of A again')


def both(fn, label):
    """the same hand edit on both boards"""
    for side in 'AB':
        fn(ROOT[side] + '/.furrow')
    log(f'=== by hand, on both: {label}')


def shards(kind, where=''):
    d = f"{ROOT['A']}/.furrow/{where}{kind}"
    out = []
    if not os.path.isdir(d):
        return out
    for n in sorted(os.listdir(d)):
        if n.endswith('.json'):
            out.append(json.load(open(os.path.join(d, n))))
    return out


def stems(where):
    d = f"{ROOT['A']}/.furrow/{where}"
    return sorted(n[:-5] for n in os.listdir(d) if n.endswith('.json')) if os.path.isdir(d) else []


def edit(path, fn):
    s = open(path).read()
    t = fn(s)
    assert s != t, path
    open(path, 'w').write(t)


def rm_f(path):
    if os.path.exists(path):
        os.remove(path)


def drop_lists(s):
    return ''.join(line for line in s.splitlines(True) if not line.rstrip().endswith(('[],', '{},')))


def value9(s):
    """a task shard's value set to 9, outside the scale; a shard without one
    gains the key"""
    if '"value":' in s:
        return re.sub(r'"value": (null|\d+)', '"value": 9', s, count=1)
    return re.sub(r'("priority": -?\d+,\n)', r'\1  "value": 9,\n', s, count=1)


def at(seq, i):
    """the i-th pick, or None where the board has fewer"""
    return seq[i] if len(seq) > i else None


def guarded(path, fn, label):
    """a hand edit of a file a pick names; nothing when the board had no pick"""
    if path is None or 'None' in path:
        results.append(('skip', 'by hand: ' + label, 'skipped', None))
        log(f'=== skipped by hand: {label} (the board has no record to pick for it)')
        return False
    both(lambda r: fn(f'{r}/{path}'), label)
    return True


def main():
    fresh()
    log('=== the board as it is (a v13 board is read by a v14 binary only after `upgrade`)')
    for a in (['board', '--json'], ['ls'], ['lint'], ['doctor', '--json'], ['upgrade'], ['upgrade', '--json']):
        cmd(a)

    log('=== an upgrade refused on a damaged board, or one that repairs it')
    e0, t0, a0 = at(stems('epics'), 0), at(stems('tasks'), 0), at(stems('archive/tasks'), 0)
    if guarded(f'epics/{e0}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 'e-copy.json')), f'cp epics/{e0}.json epics/e-copy.json'):
        cmd(['upgrade', '--yes', '--json'])
        cmd(['upgrade', '--json'])
        both(lambda r: rm_f(f'{r}/epics/e-copy.json'), 'rm epics/e-copy.json')
    if guarded(f'tasks/{t0}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 't-copy.json')), f'cp tasks/{t0}.json tasks/t-copy.json'):
        cmd(['upgrade', '--yes', '--json'])
        both(lambda r: rm_f(f'{r}/tasks/t-copy.json'), 'rm tasks/t-copy.json')
    if guarded(f'archive/tasks/{a0}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 't-copy.json')), f'cp archive/tasks/{a0}.json archive/tasks/t-copy.json'):
        cmd(['upgrade', '--yes', '--json'])
        both(lambda r: rm_f(f'{r}/archive/tasks/t-copy.json'), 'rm archive/tasks/t-copy.json')
    def to_archive(p):
        arc = os.path.join(os.path.dirname(os.path.dirname(p)), 'archive', 'epics')
        os.makedirs(arc, exist_ok=True)
        shutil.copy(p, os.path.join(arc, 'e-stray.json'))
    if guarded(f'epics/{e0}.json', to_archive, f'cp epics/{e0}.json archive/epics/e-stray.json'):
        cmd(['upgrade', '--yes', '--json'])
        both(lambda r: rm_f(f'{r}/archive/epics/e-stray.json'), 'rm archive/epics/e-stray.json')
    guarded(f'tasks/{t0}.json', lambda p: os.rename(p, os.path.join(os.path.dirname(p), 't-stray.json')), f'mv tasks/{t0}.json tasks/t-stray.json: the upgrade files it under its id')

    log('=== the upgrade')
    cmd(['upgrade', '--yes', '--json'])
    cmd(['upgrade', '--json'])

    tasks, epics = shards('tasks'), shards('epics')
    arch = shards('tasks', 'archive/')
    def by_lane(lane): return [t['id'] for t in tasks if t.get('lane') == lane]
    ready, done, backlog = by_lane('ready'), by_lane('done'), by_lane('backlog')
    t1, t2, t3, t6 = at(ready, 0), at(ready, 1), at(backlog, 0), at(ready, 2)
    def e_by(lane): return [e['id'] for e in epics if e.get('lane') == lane]
    active, someday, standing = e_by('active'), e_by('someday'), e_by('standing')
    closed = [e['id'] for e in epics if e.get('closed')]
    def members(eid): return [t['id'] for t in tasks if t.get('epic') == eid]
    e1 = next((e for e in someday if members(e)), None)
    e2 = next((e for e in someday if e != e1), None)
    e3 = at(standing, 0)
    waited_on = {d for t in tasks for d in t.get('deps') or []}
    free = [t['id'] for t in tasks if t.get('lane') == 'backlog' and not t.get('deps') and t['id'] not in waited_on and t['id'] != t3]
    t4, t5 = at(free, 0), at(free, 1)
    done_free = [t['id'] for t in tasks if t.get('lane') == 'done' and t['id'] not in waited_on]
    e_empty = [e for e in someday if not members(e) and e not in (e1, e2)]
    e4, e5 = at(e_empty, 0), at(e_empty, 1)
    ar0, ar1 = at([t['id'] for t in arch], 0), at([t['id'] for t in arch], 1)
    ea, eb, c0 = at(active, 0), at(active, 1), at(closed, 0)
    log(f'=== picked: tasks {t1} {t2} {t3} {t4} {t5} {t6}, done {at(done, 0)} {at(done_free, 0)} {at(done_free, 1)}, '
        f'archived {ar0} {ar1}; epics {e1} {e2} {e3} {e4} {e5}, active {ea} {eb}, closed {c0}')

    log('=== reads')
    for a in (['board', '--json'], ['ls', '--json'], ['ls'], ['ls', '--archived', '--json'], ['ls', '-q', 'is:actionable', '--json'],
              ['show', t1, '--json'], ['show', t1], ['show', ar0, '--json'],
              ['epic', 'ls', '--json'], ['epic', 'ls', '--all', '--json'], ['epic', 'ls'], ['epic', 'show', e1, '--json'], ['epic', 'show', e1],
              ['epic', 'show', c0, '--json'], ['epic', 'search', 'furrow', '--json'],
              ['next', '--json'], ['brief', '--json'], ['stats', '--json'], ['revisit', '--json'],
              ['search', 'shard', '--json'], ['search', 'shard', '--archived', '--json'],
              ['lint', '--json'], ['lint'], ['doctor', '--json'], ['tidy', '--json'], ['vocab', '--json'],
              ['schema', 'task'], ['schema', 'epic']):
        cmd(a)

    log('=== writes of tasks')
    cmd(['set', t1, '--add-label', 'cmp-run', '--value', '3', '--json'])
    cmd(['set', t1, t2, '--add-ref', 'docs/architecture.md:1', '--json'])
    cmd(['move', t1, 'in-progress', '--json'])
    cmd(['move', t3, 'ready', '--note', 'moved by the comparison', '--json'])
    cmd(['note', t1, '-'], stdin='a note\nof two lines\n')
    cmd(['check', t1, '--add', 'first', '--add', 'second', '--json'])
    cmd(['check', t1, '0', '--json'])
    cmd(['edit', t2, '--body', '-', '--json'], stdin='# replaced\n\nbody\n')
    cmd(['set', t2, '--add-dep', t1, '--json'])
    cmd(['done', t1, '--note', 'closed by the comparison', '--json'])
    cmd(['reconcile', t2, '--json'])
    cmd(['set', t2, '-e', e2, '--json'])
    cmd(['set', '-q', f'id:{t2},{t3}', '--due', '2027-01-31', '--json'])
    cmd(['set', '-q', f'id:{t2},{t3}', '--due', '2027-01-31', '--yes', '--json'])
    cmd(['archive', at(done, 0), '--yes', '--json'])
    cmd(['archive', '--all-repos', '--older-than', '20', '--json'])
    cmd(['archive', '--all-repos', '--older-than', '20', '--yes', '--json'])
    cmd(['unarchive', ar0, '--json'])
    cmd(['rm', t3, '--json'])
    cmd(['rm', t3, '--force', '--yes', '--json'])
    cmd(['tidy', '--done-deps', '--yes', '--json'])
    cmd(['move', t4, 'ready', '--note', 'moved by the comparison', '--json'])
    cmd(['set', t4, '--priority', '15', '--effort', '2', '--add-label', 'b,a', '--add-repo', 'owner/app', '--json'])
    cmd(['set', t5, '--add-dep', t4, '--json'])
    cmd(['set', t5, '--before', t4, '--lane', 'backlog', '--json'])
    cmd(['done', t4, '--json'])
    cmd(['reconcile', t5, '--json'])
    cmd(['move', t4, t5, 'icebox', '--json'])
    cmd(['archive', at(done_free, 0), at(done_free, 1), '--yes', '--json'])
    cmd(['unarchive', at(done_free, 0), '--json'])
    cmd(['rm', t5, '--force', '--yes', '--json'])

    log('=== writes of epics')
    cmd(['epic', 'set', e1, '--add-label', 'cmp-run', '--json'])
    cmd(['epic', 'set', e1, '--goal', 'the comparison finds 0 differences', '--json'])
    cmd(['epic', 'set', e2, '--add-dep', e1, '--json'])
    cmd(['epic', 'set', e2, '--successor', e1, '--json'])
    cmd(['epic', 'set', e1, '--anchor', '2027-02-01', '--yes', '--json'])
    cmd(['note', e1, 'a note on an epic'])
    cmd(['epic', 'move', e2, 'standing', '--note', 'the comparison', '--json'])
    cmd(['epic', 'move', e2, 'someday', '--json'])
    cmd(['epic', 'move', c0, 'someday', '--note', 'reopened by the comparison', '--json'])
    cmd(['epic', 'move', e1, 'active', '--note', 'the comparison', '--json'])
    cmd(['epic', 'done', e1, '--note', 'the comparison', '--json'])
    cmd(['epic', 'rm', e2, '--json'])
    cmd(['epic', 'rm', e2, '--force', '--yes', '--json'])
    cmd(['epic', 'rm', e3, '--force', '--yes', '--json'])
    cmd(['epic', 'set', e4, '--successor', e5, '--json'])
    cmd(['epic', 'set', e5, '--add-dep', e4, '--json'])
    cmd(['epic', 'move', e4, 'active', '--note', 'the comparison', '--json'])
    cmd(['set', t2, '-e', e4, '--json'])
    cmd(['epic', 'done', e4, '--activate', e5, '--note', 'the comparison', '--json'])
    cmd(['epic', 'move', e5, 'standing', '--json'])
    cmd(['epic', 'move', e4, e5, 'someday', '--note', 'back', '--json'])
    cmd(['epic', 'rm', e5, '--force', '--yes', '--json'])
    cmd(['lint', '--json'])
    cmd(['epic', 'ls', '--all', '--json'])
    cmd(['ls', '--json'])

    log('=== damage by hand: an epic shard copied under another name')
    if guarded(f'epics/{ea}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 'e-copy.json')), f'cp epics/{ea}.json epics/e-copy.json'):
        for a in (['lint', '--json'], ['epic', 'ls', '--json'], ['epic', 'show', ea, '--json'],
                  ['epic', 'set', ea, '--add-label', 'x', '--json'], ['epic', 'set', eb, '--add-label', 'x', '--json'],
                  ['epic', 'move', eb, 'someday', '--json'], ['epic', 'rm', eb, '--force', '--yes', '--json'],
                  ['epic', 'add', 'refused', '--json'], ['note', ea, 'a note'], ['tidy', '--unknown-keys', '--yes', '--json'],
                  ['upgrade', '--yes', '--json'], ['set', t2, '--add-label', 'still-writes', '--json'], ['doctor', '--json']):
            cmd(a)
        if guarded(f'epics/{eb}.json', lambda p: edit(p, lambda s: s.replace('{\n', '{\n  "zz_future": 1,\n', 1)), f'epics/{eb}.json gains zz_future, beside the copy'):
            for a in (['tidy', '--json'], ['tidy', '--unknown-keys', '--yes', '--json'], ['lint', '--json']):
                cmd(a)
            both(lambda r: edit(f'{r}/epics/{eb}.json', lambda s: s.replace('  "zz_future": 1,\n', '', 1)), 'the key taken out again')
        both(lambda r: rm_f(f'{r}/epics/e-copy.json'), 'rm epics/e-copy.json')

    log('=== damage by hand: an epic shard renamed, two that swapped names, and one with no id')
    if guarded(f'epics/{ea}.json', lambda p: os.rename(p, os.path.join(os.path.dirname(p), 'e-renamed.json')), f'mv epics/{ea}.json epics/e-renamed.json'):
        for a in (['lint', '--json'], ['epic', 'show', ea, '--json'], ['epic', 'set', eb, '--add-label', 'x', '--json'],
                  ['epic', 'show', ea, '--json'], ['lint', '--json']):
            cmd(a)
        both(lambda r: os.path.exists(f'{r}/epics/e-renamed.json') and os.rename(f'{r}/epics/e-renamed.json', f'{r}/epics/{ea}.json'), 'mv it back, where the write left it')
    if ea and eb:
        def swap(r):
            os.rename(f'{r}/epics/{ea}.json', f'{r}/epics/swap.tmp')
            os.rename(f'{r}/epics/{eb}.json', f'{r}/epics/{ea}.json')
            os.rename(f'{r}/epics/swap.tmp', f'{r}/epics/{eb}.json')
        both(swap, f'epics/{ea}.json and epics/{eb}.json swap names')
        for a in (['lint', '--json'], ['epic', 'set', ea, '--add-label', 'swapped', '--json'], ['lint', '--json']):
            cmd(a)

        def unswap(r):
            if json.load(open(f'{r}/epics/{ea}.json'))['id'] != ea:
                swap(r)
        both(unswap, 'swap them back where the write left them swapped')
    if guarded(f'epics/{ea}.json', lambda p: edit(p, lambda s: re.sub(r'"id": "[^"]*"', '"id": ""', s, count=1)), f'epics/{ea}.json: id -> ""'):
        for a in (['lint', '--json'], ['lint'], ['epic', 'set', eb, '--add-label', 'x', '--json'], ['epic', 'ls', '--json']):
            cmd(a)
        both(lambda r: edit(f'{r}/epics/{ea}.json', lambda s: s.replace('"id": ""', '"id": "../escaped"')), f'epics/{ea}.json: id -> "../escaped"')
        for a in (['lint', '--json'], ['epic', 'set', eb, '--add-label', 'x', '--json']):
            cmd(a)
        both(lambda r: edit(f'{r}/epics/{ea}.json', lambda s: s.replace('"id": "../escaped"', f'"id": "{ea}"')), 'the id put back')

    log('=== damage by hand: shards without the keys of their lists, and an estimate outside the scale')
    guarded(f'epics/{ea}.json', lambda p: edit(p, drop_lists), f'epics/{ea}.json loses its empty lists')
    guarded(f'tasks/{t2}.json', lambda p: edit(p, drop_lists), f'tasks/{t2}.json loses its empty lists')
    guarded(f'tasks/{t6}.json', lambda p: edit(p, value9), f'tasks/{t6}.json: value -> 9')
    for a in (['epic', 'show', ea, '--json'], ['epic', 'ls', '--json'], ['show', t2, '--json'], ['show', t6, '--json'], ['lint', '--json'], ['upgrade', '--json'],
              ['set', t6, '--add-label', 'another-task', '--json'], ['epic', 'set', eb, '--add-label', 'another-epic', '--json'],
              ['epic', 'set', ea, '--add-label', 'itself', '--json'], ['lint', '--json']):
        cmd(a)

    log('=== damage by hand: task shards')
    if guarded(f'tasks/{t2}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 't-copy.json')), f'cp tasks/{t2}.json tasks/t-copy.json'):
        for a in (['lint', '--json'], ['ls', '--json'], ['set', t6, '--add-label', 'x', '--json'], ['add', 'refused', '--json'], ['epic', 'set', ea, '--add-label', 'epics-still-write', '--json']):
            cmd(a)
        both(lambda r: rm_f(f'{r}/tasks/t-copy.json'), 'rm tasks/t-copy.json')
    if guarded(f'tasks/{t2}.json', lambda p: os.rename(p, os.path.join(os.path.dirname(p), 't-stray.json')), f'mv tasks/{t2}.json tasks/t-stray.json'):
        for a in (['lint', '--json'], ['show', t2, '--json'], ['set', t6, '--add-label', 'refiles', '--json'], ['lint', '--json']):
            cmd(a)
    if guarded(f'tasks/{t2}.json', lambda p: edit(p, lambda s: s.replace(f'"id": "{t2}"', '"id": ""')), f'tasks/{t2}.json: id -> ""'):
        for a in (['lint', '--json'], ['lint'], ['set', t6, '--add-label', 'x', '--json'], ['ls', '--json']):
            cmd(a)
        both(lambda r: edit(f'{r}/tasks/{t2}.json', lambda s: s.replace('"id": ""', '"id": "../escaped"')), f'tasks/{t2}.json: id -> "../escaped"')
        for a in (['lint', '--json'], ['set', t6, '--add-label', 'x', '--json']):
            cmd(a)
        both(lambda r: edit(f'{r}/tasks/{t2}.json', lambda s: s.replace('"id": "../escaped"', f'"id": "{t2}"')), 'the id put back')

    log('=== damage by hand: files with an empty name, a shard of each kind that holds an id, and a body')
    for kind, rid, show, write in (('tasks', t2, ['show', t2, '--json'], ['set', t6, '--add-label', 'refiles-the-empty-name', '--json']),
                                   ('epics', ea, ['epic', 'show', ea, '--json'], ['epic', 'set', eb, '--add-label', 'refiles-the-empty-name', '--json'])):
        if guarded(f'{kind}/{rid}.json', lambda p: os.rename(p, os.path.join(os.path.dirname(p), '.json')), f'mv {kind}/{rid}.json {kind}/.json'):
            for a in (['lint', '--json'], ['lint'], show, write, ['lint', '--json']):
                cmd(a)
            both(lambda r: os.path.exists(f'{r}/{kind}/.json') and os.rename(f'{r}/{kind}/.json', f'{r}/{kind}/{rid}.json'), 'mv it back, where the write left it')
    both(lambda r: open(f'{r}/bodies/.md', 'w').write('# stray\n\n<<<<<<< HEAD\n[[t-gone]]\n![](assets/gone.png)\n'), 'bodies/.md, with a conflict marker, a link to no task and an asset that is not there')
    for a in (['lint', '--json'], ['lint'], ['set', t6, '--add-label', 'beside-the-body', '--json'], ['lint', '--json']):
        cmd(a)
    both(lambda r: rm_f(f'{r}/bodies/.md'), 'rm bodies/.md')

    log('=== damage by hand: archive/')
    if guarded(f'archive/tasks/{ar1}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 't-copy.json')), f'cp archive/tasks/{ar1}.json archive/tasks/t-copy.json'):
        for a in (['lint', '--json'], ['archive', '--all-repos', '--older-than', '0', '--yes', '--json'], ['upgrade', '--yes', '--json']):
            cmd(a)
        both(lambda r: rm_f(f'{r}/archive/tasks/t-copy.json'), 'rm archive/tasks/t-copy.json')
    arc_e = at(stems('archive/epics'), 0)
    if guarded(f'archive/epics/{arc_e}.json', lambda p: shutil.copy(p, os.path.join(os.path.dirname(p), 'e-copy.json')), f'cp archive/epics/{arc_e}.json archive/epics/e-copy.json'):
        both(lambda r: edit(f'{r}/archive/epics/e-copy.json', lambda s: s.replace('{\n', '{\n  "zz_future": 1,\n', 1)), 'the copy gains zz_future')
        for a in (['lint', '--json'], ['tidy', '--unknown-keys', '--json'], ['tidy', '--unknown-keys', '--yes', '--json'], ['upgrade', '--yes', '--json']):
            cmd(a)
        both(lambda r: rm_f(f'{r}/archive/epics/e-copy.json'), 'rm archive/epics/e-copy.json')

    log('=== unknown keys, in both stores')
    guarded(f'epics/{ea}.json', lambda p: edit(p, lambda s: s.replace('{\n', '{\n  "zz_future": 1,\n', 1)), f'epics/{ea}.json gains zz_future')
    guarded(f'tasks/{t2}.json', lambda p: edit(p, lambda s: s.replace('{\n', '{\n  "zz_future": [1, 2],\n', 1)), f'tasks/{t2}.json gains zz_future')
    guarded(f'archive/epics/{arc_e}.json', lambda p: edit(p, lambda s: s.replace('{\n', '{\n  "zz_future": "x",\n', 1)), f'archive/epics/{arc_e}.json gains zz_future')
    guarded(f'archive/tasks/{ar1}.json', lambda p: edit(p, lambda s: s.replace('{\n', '{\n  "zz_future": "x",\n', 1)), f'archive/tasks/{ar1}.json gains zz_future')
    for a in (['lint', '--json'], ['tidy', '--json'], ['set', t2, '--add-label', 'keeps-the-key', '--json'], ['epic', 'set', ea, '--add-label', 'keeps-the-key', '--json'],
              ['tidy', '--unknown-keys', '--yes', '--json'], ['tidy', '--json'], ['lint', '--json']):
        cmd(a)

    log('=== a shard that cannot be read, one that is not JSON, and a lost meta.json')
    for kind, rid in (('tasks', t6), ('epics', ea)):
        if guarded(f'{kind}/{rid}.json', lambda p: os.chmod(p, 0), f'{kind}/{rid}.json cannot be read (mode 000)'):
            for a in (['ls', '--json'], ['epic', 'ls', '--json'], ['lint', '--json'], ['upgrade', '--json']):
                cmd(a)
            both(lambda r: os.chmod(f'{r}/{kind}/{rid}.json', 0o644), 'readable again')
    keep = {}

    def garble(p):
        keep[p] = open(p).read()
        open(p, 'w').write('{"id": "e-x", <<<<<<< HEAD\n')
    if guarded(f'epics/{ea}.json', garble, f'epics/{ea}.json is not JSON'):
        for a in (['epic', 'ls', '--json'], ['ls', '--json'], ['lint', '--json'], ['epic', 'set', eb, '--add-label', 'x', '--json'], ['doctor', '--json'], ['board', '--json']):
            cmd(a)
        both(lambda r: open(f'{r}/epics/{ea}.json', 'w').write(keep[f'{r}/epics/{ea}.json']), 'the shard put back')
    both(lambda r: os.rename(f'{r}/meta.json', f'{r}/meta.kept'), 'meta.json is gone')
    for a in (['ls', '--json'], ['epic', 'ls', '--json'], ['lint', '--json'], ['add', 'x', '--json'], ['epic', 'add', 'x', '--json'], ['board', '--json'], ['doctor', '--json'], ['upgrade', '--yes', '--json']):
        cmd(a)
    both(lambda r: os.rename(f'{r}/meta.kept', f'{r}/meta.json'), 'meta.json put back')

    log('=== writes that mint an id (B\'s ids are mapped onto A\'s)')
    cmd(['add', 'a task made by the comparison', '--lane', 'ready', '-e', ea, '--value', '2', '--json'], mint=True)
    cmd(['epic', 'add', 'an epic made by the comparison', '--goal', 'none', '--label', 'cmp-run', '--json'], mint=True)
    cmd(['add', '--batch', '-', '--json'], stdin='{"title": "batch one", "lane": "ready", "unfiled": true}\n{"title": "batch two", "lane": "backlog", "unfiled": true, "labels": ["b", "a"]}\n', mint=True)
    cmd(['ls', '--json'])
    cmd(['epic', 'ls', '--all', '--json'])
    cmd(['lint', '--json'])

    log('=== a board of one epic and no task, without its meta.json')
    small = f'{WORK}/small/.furrow'
    shutil.rmtree(f'{WORK}/small', ignore_errors=True)
    os.makedirs(small)
    e = env('A')
    e['FURROW_DIR'] = small
    subprocess.run([BIN['A'], 'init'], cwd=f'{WORK}/small', env=e, capture_output=True, check=True)
    subprocess.run([BIN['A'], 'epic', 'add', 'the only record'], cwd=f'{WORK}/small', env=e, capture_output=True, check=True)
    os.remove(small + '/meta.json')
    fresh(small)
    for a in (['epic', 'ls', '--json'], ['ls', '--json'], ['lint', '--json'], ['board', '--json'], ['doctor', '--json'], ['add', 'x', '--unfiled', '--json'], ['epic', 'ls', '--json']):
        cmd(a, mint=(a[0] == 'add'))
    unlock(WORK)

    out = [f'A {BIN["A"]}', f'B {BIN["B"]}', f'board {SRC}', f'log {WORK}/compare.log']
    cmds = [r for r in results if r[0] == 'cmd']
    trees = [r for r in results if r[0] == 'tree']
    skipped = [r for r in results if r[0] == 'skip']
    for name, rs in (('commands (exit code, stdout, stderr)', cmds), ('boards after each command (every file)', trees)):
        counts = {}
        for r in rs:
            key = 'same (after mapping minted ids or masking the run\'s stamps)' if 'file(s)' in r[2] else r[2]
            counts[key] = counts.get(key, 0) + 1
        out.append(f'{name}: {len(rs)}')
        for k, v in sorted(counts.items()):
            out.append(f'  {v:4d}  {k}')
    if skipped:
        out.append(f'skipped, the board having no record to pick: {len(skipped)}')
        out.extend(f'  {r[1]}' for r in skipped)
    diffs = [r for r in results if r[2] == 'DIFF']
    out.append('differences:')
    out.extend(f'  {r[0]}: {r[1]}' for r in diffs)
    if not diffs:
        out.append('  none')
    out.append(f'exit codes of the commands: {sorted(set(r[3] for r in cmds))}')
    text = '\n'.join(out)
    log('=== summary\n' + text)
    print(text)
    return 1 if diffs else 0


sys.exit(main())
