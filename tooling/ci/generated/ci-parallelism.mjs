#!/usr/bin/env node
// GENERATED from tooling/ci/ci-parallelism.mjs
// source-sha256: 45005c20fb4c06251ec99aa05b9c4087c6ff7621f7302de6dafd916eb09eaeab
// CI parallelism derived from the runner's REAL limits, not hand-picked per repo.
//
// This is the ONE canonical source. It is generated verbatim into each adopting
// repository as `tooling/ci/generated/ci-parallelism.mjs` by
// `tooling/ci/generate-copies.mjs --only ci-parallelism`; do not edit a copy. Node builtins only. Linux only: an unreadable or
// unparsable required file is exit 1 naming the path, never a default.
//
// Modes (CLOSED set, see `Mode`):
//   (none)           derive, print the three KEY=VALUE lines on stdout (append them
//                    to "$GITHUB_ENV" with the shell) and a human summary on stderr.
//   --class <class>  the job class (CLOSED set, see `JobClass`): lint | build | test | typecheck. It picks the turbo slot (lint and test 3072 MiB,
//                    build 1536 MiB, typecheck max(3072 MiB, H + 1 GiB) so a task can grow to the heap the job sets; XEMA-13831) and build and typecheck also run no tests (no jest term, like XEMA_CI_TESTS=none, which keeps the slot of its class). Missing keeps lint sizing; unknown is a usage error.
//   --report         an `if: always()` final step (cgroup v2): memory.events max/oom/oom_kill,
//                    memory.stat anon/kernel, and memory.peak labelled as including page cache.
//                    Never fails on a usage value; fails only on an unreadable file. With XEMA_CI_SAMPLE_FILE set and readable it
//                    adds the sampler's `peak anon`, `max worker RSS` and worker count (XEMA-16727).
//   --sample <file>  a background sampler (XEMA-16727, measurement only, sizes nothing): every SAMPLE_INTERVAL_MS it records the peak
//                    memory.stat anon and the jest workers' max RSS (/proc) into <file>; it ends at SAMPLE_MAX_MS or when stopped.
//
// Formula, with M = the cgroup memory limit, or the free memory (MemAvailable) when there is none, C = cores, B = M - RESERVE:
//   SLOT = the class's slot; typecheck: max(SLOT_BYTES, H + TYPECHECK_OVERHEAD), H = this node's V8 heap ceiling (follows the job's NODE_OPTIONS)
//   turbo = clamp(min(floor(B / SLOT), floor(B / (JEST_BASE + JEST_WORKER))), 1, floor(C * TURBO_CORES_PERCENT / 100))
//   jest  = clamp(min(floor((B / turbo - JEST_BASE) / JEST_WORKER), floor(C / turbo)), 1, JEST_WORKER_CAP)
//   idle  = min(JEST_WORKER, H * WORKER_IDLE_HEAP_PERCENT / 100), H = the jest workers' V8 heap ceiling
// XEMA_CI_TEST_TASKS = T (the tasks one turbo invocation runs together): turbo = min(T, max(1, floor(B / (JEST_BASE + JEST_WORKER)))),
//   jest = clamp(min(floor((B / turbo - JEST_BASE) / JEST_WORKER), max(1, floor(C / turbo))), 1, cap). M is here the lower of the cgroup limit and
//   MemAvailable, floored at RESERVE + SLOT. turbo stays T when XEMA_CI_TURBO_CONCURRENCY is already set, or under a cgroup limit when
//   MemAvailable cannot be read (with no cgroup limit that is an error).
//   Never refused: when turbo * (JEST_BASE + JEST_WORKER) > B it warns and keeps one worker per task.
// Invariants, asserted at runtime (without XEMA_CI_TEST_TASKS): turbo * (JEST_BASE + jest * JEST_WORKER) <= B, turbo * jest <= C.
import { readdirSync, readFileSync, realpathSync, renameSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import process from 'node:process';
import { setInterval } from 'node:timers';
import { pathToFileURL } from 'node:url';
import { getHeapStatistics } from 'node:v8';

const MIB = 1024 * 1024;
const GIB = 1024 * MIB;

export const Mode = Object.freeze({
  Derive: 'derive',
  Report: 'report',
  Sample: 'sample',
});

const SAMPLE_INTERVAL_MS = 5000;
// The sampler's own bound: it ends with the lane step that started it (that step's EXIT trap, integration-pass/snippets/sampler.sh), so a cancel never leaves it behind.
const SAMPLE_MAX_MS = 6 * 60 * 60 * 1000;
const SAMPLE_FILE_ENV = 'XEMA_CI_SAMPLE_FILE';

// XEMA-11444: the job class sizes the turbo slot; build-only jobs (tsc, nest build) peak near 1.5 GiB, typed lint near 3 GiB.
export const JobClass = Object.freeze({
  Lint: 'lint',
  Build: 'build',
  Test: 'test',
  Typecheck: 'typecheck',
});

// The Constant key that holds each class's slot.
const CLASS_SLOT_KEY = Object.freeze({
  [JobClass.Lint]: 'SLOT_BYTES',
  [JobClass.Build]: 'BUILD_SLOT_BYTES',
  [JobClass.Test]: 'SLOT_BYTES',
  [JobClass.Typecheck]: 'SLOT_BYTES',
});

export const EnvVar = Object.freeze({
  TurboConcurrency: 'XEMA_CI_TURBO_CONCURRENCY',
  TestMaxWorkers: 'XEMA_TEST_MAX_WORKERS',
  TestWorkerIdleMemoryLimit: 'XEMA_TEST_WORKER_IDLE_MEMORY_LIMIT',
});

export const CgroupPath = Object.freeze({
  V2MemoryMax: '/sys/fs/cgroup/memory.max',
  V2MemoryPeak: '/sys/fs/cgroup/memory.peak',
  V2MemoryEvents: '/sys/fs/cgroup/memory.events',
  V2MemoryStat: '/sys/fs/cgroup/memory.stat',
  V2CpuMax: '/sys/fs/cgroup/cpu.max',
  V1MemoryLimit: '/sys/fs/cgroup/memory/memory.limit_in_bytes',
  MemInfo: '/proc/meminfo',
});

// A cgroup v1 "no limit" is a page-rounded 2^63; anything at or above 2^60 is no limit.
const V1_UNLIMITED_BYTES = 2 ** 60;

// Each constant is overridable only through the env var of the same name.
export const Constant = Object.freeze({
  // The runner agent, turbo, pnpm, the Node parents, and page cache that cannot be reclaimed fast enough.
  RESERVE_BYTES: { env: 'XEMA_CI_RESERVE_MIB', defaultMib: 2 * 1024 },
  // The heaviest single turbo task: type-aware typescript-eslint on a Nest API package peaks 2-3 GiB
  // (the observed exit 137); tsc build/typecheck is about 1-1.5 GiB; a jest run's own budget fits inside.
  SLOT_BYTES: { env: 'XEMA_CI_SLOT_MIB', defaultMib: 3 * 1024 },
  // XEMA-11444: the slot of a build class job, whose heaviest task is tsc or nest build.
  BUILD_SLOT_BYTES: { env: 'XEMA_CI_BUILD_SLOT_MIB', defaultMib: 1536 },
  // XEMA-13831: what a typecheck task needs beyond its V8 heap (the node's own non-heap memory, tsc's native buffers); its slot is H + this.
  TYPECHECK_OVERHEAD_BYTES: { env: 'XEMA_CI_TYPECHECK_OVERHEAD_MIB', defaultMib: 1024 },
  // Jest parent + its embedded Postgres (globalSetup, shared_buffers 128 MB) + the ts-jest compile cache.
  JEST_BASE_BYTES: { env: 'XEMA_CI_JEST_BASE_MIB', defaultMib: 768 },
  // One ts-jest worker running Nest/Prisma specs. Also the worker idle memory limit (see `workerIdleMemoryLimit`), so a
  // leaking worker is recycled between files instead of growing to the cgroup kill.
  JEST_WORKER_BYTES: { env: 'XEMA_CI_JEST_WORKER_MIB', defaultMib: 640 },
});

export const JEST_WORKER_CAP = 8;

// XEMA-10843: jest compares workerIdleMemoryLimit with a worker's heapUsed, which never passes the V8 heap ceiling, so a limit at or
// above the ceiling never recycles a worker: it runs every file until it dies of heap exhaustion. The limit is the worker budget, but
// never more than this share of the ceiling, which leaves a file room to run after a worker was kept at just under the limit.
export const WORKER_IDLE_HEAP_PERCENT = 75;

// XEMA-9022: the share of the cores turbo may use, an integer 1-100; 50 is the long-standing floor(C / 2).
export const TURBO_CORES_PERCENT = { env: 'XEMA_CI_TURBO_CORES_PERCENT', default: 50 };

// The test tasks one turbo invocation runs together: the jest memory budget is split across them (each holds a jest parent and its workers),
// so turbo x (JEST_BASE + jest x JEST_WORKER) <= budget holds for what really runs at once. Unset: sized by the core share.
export const TEST_TASKS = { env: 'XEMA_CI_TEST_TASKS' };

function parsePositiveInteger(text, source) {
  const value = text.trim();
  if (!/^\d+$/.test(value)) {
    throw new Error(`${source}: expected a non-negative integer, got ${JSON.stringify(value.slice(0, 80))}`);
  }
  return Number(value);
}

function mustRead(readFile, file) {
  try {
    return readFile(file);
  } catch (error) {
    throw new Error(`cannot read ${file}: ${error.message}`);
  }
}

/** The file's text, or null when it does not exist (ENOENT). Any other read error throws naming the file. */
function readOptional(readFile, file) {
  try {
    return readFile(file);
  } catch (error) {
    if (error?.code === 'ENOENT') return null;
    throw new Error(`cannot read ${file}: ${error.message}`);
  }
}

function readMemInfoBytes(readFile, field) {
  const text = mustRead(readFile, CgroupPath.MemInfo);
  const match = new RegExp(`^${field}:\\s+(\\d+)\\s+kB\\s*$`, 'm').exec(text);
  if (!match) throw new Error(`${CgroupPath.MemInfo}: no ${field} line`);
  return Number(match[1]) * 1024;
}

export const readMemTotalBytes = (readFile) => readMemInfoBytes(readFile, 'MemTotal');

/**
 * The cgroup limit, or null when there is none. No limit file at all (ENOENT on both; the cgroup v2 root, as on GitHub-hosted
 * runners, has no `memory.max`), `max` and the v1 sentinel each mean there is NO cgroup limit.
 */
function readCgroupLimitBytes(readFile) {
  let file;
  let text = null;
  for (file of [CgroupPath.V2MemoryMax, CgroupPath.V1MemoryLimit]) {
    text = readOptional(readFile, file);
    if (text !== null) break;
  }
  if (text === null) return null;
  const raw = text.trim();
  if (raw === 'max') return null;
  const limit = parsePositiveInteger(raw, file);
  if (limit === 0) throw new Error(`${file}: a zero memory limit`);
  return limit >= V1_UNLIMITED_BYTES ? null : limit;
}

/** The most this job could ever hold: min(cgroup limit, MemTotal). An unreadable /proc/meminfo always throws. */
export function readMemoryCeilingBytes(readFile) {
  const memTotal = readMemTotalBytes(readFile);
  return Math.min(readCgroupLimitBytes(readFile) ?? memTotal, memTotal);
}

/**
 * M, what this job may plan for. With a cgroup limit: the ceiling. Without one the host's memory is shared with the jobs
 * already running there, so M is MemAvailable at the moment of the call, never the whole machine. Two jobs that start
 * together still read the same free memory.
 */
export function readMemoryLimitBytes(readFile) {
  const ceiling = readMemoryCeilingBytes(readFile);
  if (readCgroupLimitBytes(readFile) !== null) return ceiling;
  return Math.min(readMemInfoBytes(readFile, 'MemAvailable'), ceiling);
}

/** MemAvailable in bytes, or null when /proc/meminfo states none (an unreadable file has already thrown in `readMemoryCeilingBytes`). */
function readAvailableBytes(readFile) {
  const text = mustRead(readFile, CgroupPath.MemInfo);
  return /^MemAvailable:/m.test(text) ? readMemInfoBytes(readFile, 'MemAvailable') : null;
}

/** C = ceil(quota / period) of cgroup v2 `cpu.max`, bounded by the available cores. */
export function readCpuCount(readFile, availableCores) {
  const text = readOptional(readFile, CgroupPath.V2CpuMax);
  if (text === null) return availableCores; // cgroup v1 or no cpu controller: the cores the OS reports are the bound
  const match = /^(max|\d+)\s+(\d+)\s*$/.exec(text.trim());
  if (!match) throw new Error(`${CgroupPath.V2CpuMax}: expected "<quota|max> <period>", got ${JSON.stringify(text.trim().slice(0, 80))}`);
  if (match[1] === 'max') return availableCores;
  const period = Number(match[2]);
  if (period === 0) throw new Error(`${CgroupPath.V2CpuMax}: a zero period`);
  return Math.min(availableCores, Math.max(1, Math.ceil(Number(match[1]) / period)));
}

export function readConstants(env) {
  const out = {};
  for (const [key, spec] of Object.entries(Constant)) {
    const override = env[spec.env];
    // An empty value (an unset repo variable rendered into the env) is unset: the default.
    let mib = spec.defaultMib;
    if (override !== undefined && override !== '') {
      mib = parsePositiveInteger(override, spec.env);
      if (!Number.isSafeInteger(mib) || mib <= 0) {
        throw new Error(`${spec.env}: expected a positive integer, got ${JSON.stringify(override.trim().slice(0, 80))}`);
      }
    }
    out[key] = mib * MIB;
  }
  const pct = env[TURBO_CORES_PERCENT.env];
  out.TURBO_CORES_PERCENT = TURBO_CORES_PERCENT.default;
  if (pct !== undefined && pct !== '') {
    const value = parsePositiveInteger(pct, TURBO_CORES_PERCENT.env);
    if (value < 1 || value > 100) {
      throw new Error(`${TURBO_CORES_PERCENT.env}: expected an integer from 1 to 100, got ${JSON.stringify(pct.trim().slice(0, 80))}`);
    }
    out.TURBO_CORES_PERCENT = value;
  }
  const tasks = env[TEST_TASKS.env];
  if (tasks !== undefined && tasks !== '') {
    const value = parsePositiveInteger(tasks, TEST_TASKS.env);
    if (value < 1) throw new Error(`${TEST_TASKS.env}: expected a positive integer, got ${JSON.stringify(tasks.trim().slice(0, 80))}`);
    out.TEST_TASKS = value;
  }
  return out;
}

const clamp = (value, low, high) => Math.min(Math.max(value, low), high);

/**
 * jest's workerIdleMemoryLimit: the worker budget, capped at WORKER_IDLE_HEAP_PERCENT of the heap ceiling the workers run with.
 * `MB` is the unit jest reads as 10^6 bytes, so the limit jest applies is at or below the MiB value computed here.
 */
export function workerIdleMemoryLimit(workerBytes, heapLimitBytes) {
  if (!Number.isSafeInteger(heapLimitBytes) || heapLimitBytes <= 0) throw new Error(`invalid heap ceiling ${heapLimitBytes}`);
  const bytes = Math.min(workerBytes, Math.floor((heapLimitBytes * WORKER_IDLE_HEAP_PERCENT) / 100));
  return `${Math.floor(bytes / MIB)}MB`;
}

/** The most turbo tasks the core share allows (XEMA-9022). */
const turboCoreCap = (cores, percent) => Math.max(1, Math.floor((cores * percent) / 100));

/**
 * Pure: memory bytes, core count and the jest workers' V8 heap ceiling in, the three settings and the budget out.
 * XEMA-8653: runsTests false (XEMA_CI_TESTS=none or the build job class: the pass runs no tests) sizes turbo by the slot alone; there is no jest term, jest is null and the invariant is skipped.
 */
export function deriveParallelism({ memoryBytes, cores, constants, heapLimitBytes, runsTests = true, capTestTasks = false }) {
  const { RESERVE_BYTES, SLOT_BYTES, JEST_BASE_BYTES, JEST_WORKER_BYTES } = constants;
  const idleLimit = workerIdleMemoryLimit(JEST_WORKER_BYTES, heapLimitBytes);
  const coreCap = turboCoreCap(cores, constants.TURBO_CORES_PERCENT ?? TURBO_CORES_PERCENT.default);
  const budget = memoryBytes - RESERVE_BYTES;
  if (budget < SLOT_BYTES) {
    throw new Error(
      `runner too small: ${memoryBytes / GIB} GiB memory leaves ${budget / GIB} GiB after the ${RESERVE_BYTES / GIB} GiB reserve, ` +
        `but one turbo slot needs ${SLOT_BYTES / GIB} GiB`,
    );
  }
  if (!Number.isInteger(cores) || cores < 1) throw new Error(`invalid core count ${cores}`);
  // XEMA-8653: turbo is also capped so one jest worker per slot fits (a slot with a fat SLOT but a fatter JEST_WORKER
  // would otherwise break the invariant below); the jest clamp to 1 then holds by construction.
  if (!runsTests) {
    const turbo = clamp(Math.floor(budget / SLOT_BYTES), 1, coreCap);
    return { turbo, jest: null, budget, jestMemoryBytes: 0, workerIdleMemoryLimit: idleLimit };
  }
  if (constants.TEST_TASKS !== undefined) {
    // XEMA_CI_TEST_TASKS: the invocation runs that many test tasks together. Never refused. capTestTasks starts only as many as the memory holds
    // at one worker each, at least one; each started task gets the workers its share holds. When one worker per task does not fit, it warns.
    const tasks = constants.TEST_TASKS;
    const need = JEST_BASE_BYTES + JEST_WORKER_BYTES;
    const fits = Math.max(1, Math.floor(budget / need));
    const turbo = capTestTasks ? Math.min(tasks, fits) : tasks;
    const jest = clamp(
      Math.min(Math.floor((budget / turbo - JEST_BASE_BYTES) / JEST_WORKER_BYTES), Math.max(1, Math.floor(cores / turbo))),
      1,
      JEST_WORKER_CAP,
    );
    const warning = turbo * need > budget
      ? `::warning::${turbo} test tasks run together and each needs at least ${need / MIB} MiB (jest base + one worker), ${(turbo * need) / MIB} MiB in all, ` +
        `but the budget is ${budget / MIB} MiB` +
        (capTestTasks ? '' : `: turbo is not capped here; set the repository variable ${EnvVar.TurboConcurrency} to ${fits} or less if the runner is killed`)
      : null;
    return { turbo, jest, budget, jestMemoryBytes: turbo * (JEST_BASE_BYTES + jest * JEST_WORKER_BYTES), workerIdleMemoryLimit: idleLimit, warning };
  }
  const turboForOneJest = Math.floor(budget / (JEST_BASE_BYTES + JEST_WORKER_BYTES));
  if (turboForOneJest < 1) {
    throw new Error(
      `runner too small: ${budget / GIB} GiB after the reserve, but one test task needs ${(JEST_BASE_BYTES + JEST_WORKER_BYTES) / MIB} MiB ` +
        `(XEMA_CI_JEST_BASE_MIB + XEMA_CI_JEST_WORKER_MIB)`,
    );
  }
  const turbo = clamp(
    Math.min(Math.floor(budget / SLOT_BYTES), turboForOneJest),
    1,
    coreCap,
  );
  const perSlot = budget / turbo;
  const jest = clamp(
    Math.min(Math.floor((perSlot - JEST_BASE_BYTES) / JEST_WORKER_BYTES), Math.floor(cores / turbo)),
    1,
    JEST_WORKER_CAP,
  );
  if (turbo * (JEST_BASE_BYTES + jest * JEST_WORKER_BYTES) > budget || turbo * jest > cores) {
    throw new Error(`invariant broken: turbo ${turbo} x jest ${jest} does not fit ${budget / GIB} GiB / ${cores} cores ` +
        `(XEMA_CI_RESERVE_MIB, XEMA_CI_SLOT_MIB, XEMA_CI_JEST_BASE_MIB, XEMA_CI_JEST_WORKER_MIB leave no room for one jest worker)`);
  }
  return {
    turbo,
    jest,
    budget,
    jestMemoryBytes: turbo * (JEST_BASE_BYTES + jest * JEST_WORKER_BYTES),
    workerIdleMemoryLimit: idleLimit,
  };
}

export function toEnvLines(result) {
  return [
    `${EnvVar.TurboConcurrency}=${result.turbo}`,
    `${EnvVar.TestMaxWorkers}=${result.jest ?? 1}`,
    `${EnvVar.TestWorkerIdleMemoryLimit}=${result.workerIdleMemoryLimit}`,
  ];
}

export function summarize({ memoryBytes, cores, result }) {
  return (
    `ci-parallelism: M=${memoryBytes / GIB} GiB C=${cores} B=${result.budget / GIB} GiB -> ` +
    (result.jest === null
      ? `turbo ${result.turbo} x jest n/a (no tests run)`
      : `turbo ${result.turbo} x jest ${result.jest} (${result.turbo * result.jest} workers, ` +
        `${result.jestMemoryBytes / GIB} GiB of ${result.budget / GIB} GiB)`)
  );
}

/**
 * The heap ceiling defaults to this node's own: the module runs in the step that runs jest, under the same NODE_OPTIONS and machine,
 * so its V8 heuristic gives the ceiling jest's forked workers get.
 */
export function deriveFromRunner({
  readFile, availableCores, env, jobClass = JobClass.Lint, heapLimitBytes = getHeapStatistics().heap_size_limit,
}) {
  if (!(jobClass in CLASS_SLOT_KEY)) throw new Error(`unknown job class ${JSON.stringify(jobClass)}; expected ${Object.values(JobClass).join(' | ')}`);
  const cores = readCpuCount(readFile, availableCores);
  const constants = readConstants(env);
  let slotBytes = constants[CLASS_SLOT_KEY[jobClass]];
  // XEMA-13831: a typecheck task (tsc plus type-aware lint in one node) can grow to the heap the job sets, so its slot follows that heap.
  if (jobClass === JobClass.Typecheck) slotBytes = Math.max(slotBytes, heapLimitBytes + constants.TYPECHECK_OVERHEAD_BYTES);
  // A host that is busy right now slows the job to one task at a time; only a runner whose ceiling cannot hold one task is refused.
  let memoryBytes = Math.min(readMemoryCeilingBytes(readFile), Math.max(readMemoryLimitBytes(readFile), constants.RESERVE_BYTES + slotBytes));
  // A test call holds a jest parent and its workers per task, so its tasks are sized by the memory that is free now, under a cgroup limit too.
  // A turbo concurrency the job already carries is the runner's own choice and is left alone.
  const available = constants.TEST_TASKS === undefined || env[EnvVar.TurboConcurrency] ? null : readAvailableBytes(readFile);
  if (available !== null) memoryBytes = Math.min(memoryBytes, Math.max(available, constants.RESERVE_BYTES + slotBytes));
  const result = deriveParallelism({
    memoryBytes, cores, constants: { ...constants, SLOT_BYTES: slotBytes }, heapLimitBytes, capTestTasks: available !== null,
    runsTests: jobClass !== JobClass.Build && jobClass !== JobClass.Typecheck && env.XEMA_CI_TESTS !== 'none',
  });
  return { memoryBytes, cores, result };
}

function readKeyedCounters(readFile, file, keys) {
  const text = mustRead(readFile, file);
  const out = {};
  for (const key of keys) {
    const match = new RegExp(`^${key} (\\d+)\\s*$`, 'm').exec(text);
    if (!match) throw new Error(`${file}: no "${key}" line`);
    out[key] = Number(match[1]);
  }
  return out;
}

/** cgroup v2 only: the pressure counters, the end-of-job memory.stat and the (page-cache-inclusive) peak. */
export function readMemoryPressure(readFile) {
  const events = readKeyedCounters(readFile, CgroupPath.V2MemoryEvents, ['max', 'oom', 'oom_kill']);
  const stat = readKeyedCounters(readFile, CgroupPath.V2MemoryStat, ['anon', 'kernel']);
  const peak = parsePositiveInteger(mustRead(readFile, CgroupPath.V2MemoryPeak), CgroupPath.V2MemoryPeak);
  return { events, stat, peak };
}

/**
 * The always-run report. It never fails on a usage value, only on an unreadable file. The
 * recalibration signals are a non-zero oom_kill and high `max` counts; `memory.peak` includes
 * page cache and is printed for reference only.
 */
export function reportPressure({ readFile }) {
  const memoryBytes = readMemoryCeilingBytes(readFile);
  const { events, stat, peak } = readMemoryPressure(readFile);
  const gib = (bytes) => (bytes / GIB).toFixed(2);
  return (
    `ci-parallelism pressure: oom_kill=${events.oom_kill} oom=${events.oom} max=${events.max} ` +
    `| end of job: anon ${gib(stat.anon)} GiB, kernel ${gib(stat.kernel)} GiB of M ${memoryBytes / GIB} GiB ` +
    `| memory.peak ${gib(peak)} GiB (includes page cache; not a sizing signal)` +
    describeSample(readFile, process.env[SAMPLE_FILE_ENV])
  );
}

// Node options that take their value as the next argument (`--flag=value` is one token): that value is not the script.
const NODE_SEPARATE_VALUE_FLAGS = new Set(['-r', '--require', '--import', '--loader', '--experimental-loader', '-e', '--eval', '-p', '--print', '-C', '--conditions', '--inspect-port', '--env-file', '--title', '--input-type']);

/**
 * True for a node process whose script (the first argv element after the executable that is neither a flag nor the value of a separate-value flag such as `--require x`) is a jest or vitest
 * entry or worker. Judged from the argv elements, never from a word in the joined string: a pnpm, turbo or bash parent whose arguments
 * mention jest is not a worker. `cmdline` is the raw /proc cmdline (NUL separated).
 */
export function isTestWorkerCmdline(cmdline) {
  const argv = cmdline.split('\0').filter((a) => a !== '');
  if (!/(^|\/)node(js)?$/.test(argv[0] ?? '')) return false;
  let script;
  for (let i = 1; i < argv.length; i++) {
    const arg = argv[i];
    if (!arg.startsWith('-')) {
      script = arg;
      break;
    }
    if (NODE_SEPARATE_VALUE_FLAGS.has(arg)) i++;
  }
  if (script === undefined) return false;
  return /\/(jest-worker|jest|vitest)\//.test(script) || /(^|\/)(jest|vitest)(\.m?c?js)?$/.test(script) || /(^|\/)processChild\.js$/.test(script);
}

/**
 * The RSS (bytes) of every jest or vitest worker process, read from /proc (Linux only, no `ps`): a process counts when isTestWorkerCmdline
 * accepts its cmdline; the RSS is VmRSS of its status. A process that exits between the listing and the read is skipped.
 * XEMA-18930: on a shared runner /proc lists other jobs' processes too, so a process counts only when its /proc/<pid>/cgroup equals
 * /proc/self/cgroup (the sampler's own cgroup, which a cgroup namespace makes the job's container). The cgroup filter is used rather
 * than the descendant tree because it needs no parent walk and survives reparenting of the nohup'd sampler. When the own cgroup is
 * unreadable (no cgroup fs) the filter is off: this is measurement, never a gate. `procRoot` is a parameter for tests.
 */
export function readWorkerRss({ listDir, readFile, procRoot = '/proc' }) {
  const rss = [];
  let own;
  try {
    own = readFile(`${procRoot}/self/cgroup`);
  } catch {
    own = undefined;
  }
  for (const entry of listDir(procRoot)) {
    if (!/^\d+$/.test(entry)) continue;
    try {
      if (own !== undefined && readFile(`${procRoot}/${entry}/cgroup`) !== own) continue;
      if (!isTestWorkerCmdline(readFile(`${procRoot}/${entry}/cmdline`))) continue;
      const kib = /^VmRSS:\s+(\d+)\s+kB$/m.exec(readFile(`${procRoot}/${entry}/status`));
      if (kib) rss.push(Number(kib[1]) * 1024);
    } catch {
      // gone between the listing and the read
    }
  }
  return rss;
}

/** Folds one tick (anon bytes, worker RSS bytes) into the running peaks; the worker count is the count at the highest max RSS. */
export function foldSample(peak, anon, workerRss) {
  const max = workerRss.length === 0 ? 0 : Math.max(...workerRss);
  const next = { anon: Math.max(peak.anon, anon), maxRss: peak.maxRss, workers: peak.workers };
  if (max > peak.maxRss) {
    next.maxRss = max;
    next.workers = workerRss.length;
  }
  return next;
}

export function formatSample(peak) {
  return `anon=${peak.anon} maxrss=${peak.maxRss} workers=${peak.workers}`;
}

export function parseSample(text) {
  const m = /^anon=(\d+) maxrss=(\d+) workers=(\d+)\s*$/.exec(text);
  if (!m) throw new Error(`unparsable sample file content: ${JSON.stringify(text.slice(0, 80))}`);
  return { anon: Number(m[1]), maxRss: Number(m[2]), workers: Number(m[3]) };
}

/** The sampler's part of the report line; empty when the sampler never wrote (it is evidence, not a gate). */
export function describeSample(readFile, file) {
  if (!file) return '';
  let text;
  try {
    text = readFile(file);
  } catch {
    return '';
  }
  // XEMA-17304: an empty or half-written file (the sampler is killed mid-run) is no sample, never a failure of the report.
  let peak;
  try {
    peak = parseSample(text);
  } catch {
    return ' | peak sample unreadable (empty or partial file), skipped';
  }
  return ` | peak anon ${(peak.anon / GIB).toFixed(2)} GiB, max worker RSS ${(peak.maxRss / GIB).toFixed(2)} GiB, ${peak.workers} workers at that peak`;
}

function runSampler(file) {
  // A lane step starts its own sampler and ends it with the step, so a later step's sampler continues the peak the earlier one left in the file.
  let peak = { anon: 0, maxRss: 0, workers: 0 };
  try {
    peak = parseSample(readFileSync(file, 'utf8'));
  } catch {
    // no earlier sample (or an unreadable one): a fresh peak
  }
  const deadline = Date.now() + SAMPLE_MAX_MS;
  const tick = () => {
    try {
      const { anon } = readKeyedCounters((f) => readFileSync(f, 'utf8'), CgroupPath.V2MemoryStat, ['anon']);
      peak = foldSample(peak, anon, readWorkerRss({ listDir: readdirSync, readFile: (f) => readFileSync(f, 'utf8') }));
      // XEMA-17304: write beside, then rename into place (atomic on one filesystem), so a reader never sees a truncated file.
      writeFileSync(`${file}.tmp`, `${formatSample(peak)}\n`);
      renameSync(`${file}.tmp`, file);
    } catch {
      // a failed tick is a missed sample, never a failure of the job
    }
    if (Date.now() >= deadline) process.exit(0);
  };
  tick();
  setInterval(tick, SAMPLE_INTERVAL_MS);
}

/** The mode and the job class (undefined when `--class` is absent). Unknown flags, a missing or unknown class are usage errors. */
function parseArgs(argv) {
  const flags = argv.slice(2);
  const usage = () => new Error(`usage: ci-parallelism.mjs [--report] [--sample <file>] [--class ${Object.values(JobClass).join('|')}]; got ${flags.join(' ') || '(none)'}`);
  let mode = Mode.Derive;
  let jobClass;
  let sampleFile;
  for (let i = 0; i < flags.length; i += 1) {
    if (flags[i] === '--report' && mode === Mode.Derive) mode = Mode.Report;
    else if (flags[i] === '--sample' && mode === Mode.Derive && flags[i + 1] !== undefined && !flags[i + 1].startsWith('--')) {
      mode = Mode.Sample;
      sampleFile = flags[i + 1];
      i += 1;
    }
    else if (flags[i] === '--class' && jobClass === undefined && Object.values(JobClass).includes(flags[i + 1])) {
      jobClass = flags[i + 1];
      i += 1;
    } else throw usage();
  }
  return { mode, jobClass, sampleFile };
}

function main(argv) {
  const readFile = (file) => readFileSync(file, 'utf8');
  const { mode, jobClass, sampleFile } = parseArgs(argv);
  if (mode === Mode.Sample) {
    runSampler(sampleFile);
    return;
  }
  if (mode === Mode.Report) {
    process.stderr.write(`${reportPressure({ readFile })}\n`);
    return;
  }
  const derived = deriveFromRunner({ readFile, availableCores: os.availableParallelism(), env: process.env, ...(jobClass === undefined ? {} : { jobClass }) });
  process.stderr.write(`${summarize(derived)}\n`);
  if (derived.result.warning) process.stderr.write(`${derived.result.warning}\n`);
  process.stdout.write(`${toEnvLines(derived.result).join('\n')}\n`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  try {
    main(process.argv);
  } catch (error) {
    process.stderr.write(`::error::${error.message}\n`);
    process.exitCode = 1;
  }
}
