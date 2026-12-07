"""Recover extracted streamed DDS textures without modifying extraction sources."""

import argparse
from collections import Counter
from concurrent.futures import ProcessPoolExecutor, as_completed
import json
import multiprocessing
import os
from pathlib import Path
import shutil
import sys
from datetime import datetime, timezone

sys.dont_write_bytecode = True

from dds_stream import Texture
from texture_worker import initialize_converter, process_texture


GIB = 1024 ** 3


def candidates(root):
    for folder, directories, files in os.walk(root, followlinks=False):
        directories[:] = sorted(d for d in directories if d.lower() != '_conversion')
        names = {name.lower() for name in files}
        for name in sorted(files):
            lower = name.lower()
            path = Path(folder) / name
            if lower.endswith(('.dds', '.dds.a')):
                yield path, None
            elif lower.endswith('.dds.1') and lower[:-2] not in names:
                yield path, 'Missing DDS base header; preserved sidecars require re-extraction'
            elif lower.endswith('.dds.1a') and lower[:-3] + '.a' not in names:
                yield path, 'Missing attached-alpha DDS header; requires re-extraction'


def append_record(report, record):
    record['time'] = datetime.now(timezone.utc).isoformat()
    report.write(json.dumps(record, ensure_ascii=True) + '\n')
    report.flush()


def completed_sources(report_path, output):
    completed = set()
    if report_path.exists():
        with report_path.open(encoding='utf-8') as stream:
            for line in stream:
                try:
                    record = json.loads(line)
                except json.JSONDecodeError:
                    continue
                if record.get('status') == 'completed' and all(
                        (output / name).is_file() for name in record.get('outputs', [])):
                    completed.add(record['source'])
    return completed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--input', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--dll', type=Path)
    parser.add_argument('--workers', type=int, choices=range(1, 9), default=3,
                        help='Persistent converter processes (default: 3)')
    parser.add_argument('--free-space-gib', type=float, default=30)
    parser.add_argument('--keep-dds', action='store_true',
                        help='Retain assembled DDS for all supported textures')
    args = parser.parse_args()
    if sys.platform != 'win32':
        parser.error('Texture recovery currently requires Windows')
    root, output = args.input.resolve(), args.output.resolve()
    if not root.is_dir():
        parser.error('Input directory does not exist')
    conversion_root = root / '_conversion'
    allowed_nested_output = conversion_root in output.parents
    if (root == output or output in root.parents
            or (root in output.parents and not allowed_nested_output)):
        parser.error('Nested output must be beneath input/_conversion; output cannot equal or contain input')
    if args.free_space_gib < 1:
        parser.error('Free-space floor must be at least 1 GiB')
    output.mkdir(parents=True, exist_ok=True)
    lock = output / '.recovery.lock'
    try:
        with lock.open('x', encoding='ascii') as stream:
            stream.write(str(os.getpid()))
    except FileExistsError:
        parser.error('Output is locked; remove stale .recovery.lock only after confirming its process has ended')
    try:
        return run(root, output, args)
    finally:
        lock.unlink(missing_ok=True)


def run(root, output, args):
    report_path = output / 'recovery.jsonl'
    completed = completed_sources(report_path, output)
    counts = Counter()
    with report_path.open('a', encoding='utf-8', newline='\n') as report:
        jobs = planned_jobs(root, completed, report, counts)
        with ProcessPoolExecutor(max_workers=args.workers,
                                 mp_context=multiprocessing.get_context('spawn'),
                                 initializer=initialize_converter,
                                 initargs=(args.dll,)) as pool:
            result = run_batches(jobs, pool, output, args, report, counts)
    print(json.dumps(dict(counts)), flush=True)
    return result or (1 if counts['failed'] else 0)


def record_result(report, counts, record):
    append_record(report, record)
    counts[record['status']] += 1
    if record.get('error'):
        print(f"{record['status'].upper()} {record['source']}: {record['error']}", flush=True)
    if record.get('recovery_note'):
        print(f"RECOVERED_TOP_LEVEL {record['source']}: {record['recovery_note']}", flush=True)
    if sum(counts.values()) % 100 == 0:
        print(json.dumps(dict(counts)), flush=True)


def planned_jobs(root, completed, report, counts):
    for path, issue in candidates(root):
        relative = path.relative_to(root)
        if str(relative) in completed:
            counts['already_completed'] += 1
            continue
        try:
            if issue:
                raise ValueError(issue)
            yield Texture.read(path), relative
        except (OSError, ValueError) as error:
            record_result(report, counts, {'source': str(relative),
                                          'status': 'failed', 'error': str(error)})


def run_batches(jobs, pool, output, args, report, counts):
    floor = int(args.free_space_gib * GIB)
    pending = None
    exhausted = False
    stop_file = output / '.stop-recovery'
    while True:
        if stop_file.exists():
            print('Stopped by .stop-recovery after completing the active batch', flush=True)
            return 4
        batch = []
        reserved = 0
        free = shutil.disk_usage(output).free
        while len(batch) < args.workers and not exhausted:
            if pending is None:
                pending = next(jobs, None)
            if pending is None:
                exhausted = True
                break
            texture, relative = pending
            allowance = texture.footprint(args.keep_dds)
            if free - reserved - allowance < floor:
                if batch:
                    break
                record_result(report, counts, {
                    'source': str(relative), 'status': 'stopped_disk_floor',
                    'free_bytes': free, 'allowance_bytes': allowance,
                })
                print(f'Stopped before {relative}: preserve {args.free_space_gib:g} GiB free', flush=True)
                return 2
            batch.append(pending)
            reserved += allowance
            pending = None
        if stop_file.exists():
            print('Stopped by .stop-recovery before starting the next batch', flush=True)
            return 4
        if not batch:
            return 0
        # All batch footprints are reserved together; no new work is submitted
        # until every result has been journaled and free space is read again.
        futures = {}
        fatal = False
        for texture, relative in batch:
            try:
                future = pool.submit(process_texture, texture, relative, output, args.keep_dds)
                futures[future] = relative
            except Exception as error:
                record_result(report, counts, {'source': str(relative),
                                              'status': 'fatal_worker', 'error': str(error)})
                fatal = True
                break
        for future in as_completed(futures):
            try:
                record = future.result()
            except Exception as error:
                record = {'source': str(futures[future]),
                          'status': 'fatal_worker', 'error': str(error)}
            record_result(report, counts, record)
            if record['status'].startswith('fatal_'):
                fatal = True
        if fatal:
            return 3


if __name__ == '__main__':
    raise SystemExit(main())
