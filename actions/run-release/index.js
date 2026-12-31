// SPDX-License-Identifier: BSD-3-Clause
//
// What action.yml runs: at its step it starts the program, and GitHub runs it once more when the job ends, whether that failed or
// not. Only an action in JavaScript gets the second run.
'use strict'
const { spawn, spawnSync } = require('node:child_process')
const { createHash, randomBytes } = require('node:crypto')
const fs = require('node:fs')
const path = require('node:path')
const { setTimeout: sleep } = require('node:timers/promises')

const ENDED_WITHIN = 20_000

const { GITHUB_WORKSPACE: workspace, RUNNER_TEMP: temp } = process.env
const input = name => (process.env[`INPUT_${name.toUpperCase()}`] ?? '').trim()
const lines = name => input(name).split('\n').map(line => line.trim()).filter(Boolean)
const say = (command, text) =>
  console.log(`::${command}::${text.replaceAll('%', '%25').replaceAll('\r', '%0D').replaceAll('\n', '%0A')}`)
const read = file => fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : ''
const save = (file, name, value) => fs.appendFileSync(process.env[file], `${name}=${value}\n`)
const project = path.basename(input('repository') || input('program'))

function run(program, args, cwd, otherwise) {
  const { status, stdout, error } = spawnSync(program, args,
    { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'], env: { ...process.env, GIT_TERMINAL_PROMPT: '0' } })
  if (status !== 0) throw new Error(`${otherwise}: ${program} ${error?.code ?? `ended with ${status}`}`)
  return stdout
}

// The program of the release that ref names, never of another: a commit or a branch that is no release has none.
function released(repository, ref, dir) {
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository)) throw new Error(`repository: '${repository}' is not OWNER/NAME`)
  const source = `https://github.com/${repository}`
  const commits = new Map()
  for (const line of run('git', ['ls-remote', '--tags', source], dir, `cannot read the tags of ${source}`).trim().split('\n')) {
    const [commit, tag] = line.split('\t')
    // An annotated tag has a second line, with the commit that it is of.
    commits.set(tag?.replace(/^refs\/tags\//, '').replace(/\^\{\}$/, ''), commit)
  }
  const tags = [...commits.keys()].filter(tag => /^v\d+\.\d+\.\d+(-rc\.\d+)?$/.test(tag) && [tag, commits.get(tag)].includes(ref))
  // The commit of a release may have the tags of its rehearsals too.
  const tag = tags.find(tag => !tag.includes('-')) ?? tags[0]
  if (!tag) throw new Error(`'${ref}' is no release of ${project}: name one, as vX.Y.Z or by its whole commit, or give a program`)

  const name = `${project}-linux-${{ x64: 'amd64', arm64: 'arm64' }[process.arch]}`
  const file = path.join(dir, name)
  for (const one of ['SHA256SUMS', name]) {
    run('curl', ['-fsSL', '--retry', '3', '-o', path.join(dir, one), `${source}/releases/download/${tag}/${one}`], dir,
      `cannot fetch ${one} of ${project} ${tag}, which is there once that is published`)
  }
  const sum = createHash('sha256').update(fs.readFileSync(file)).digest('hex')
  if (!read(path.join(dir, 'SHA256SUMS')).split('\n').includes(`${sum}  ${name}`)) {
    throw new Error(`${name} of ${project} ${tag} is not what the release's SHA256SUMS says`)
  }
  fs.chmodSync(file, 0o700)
  const want = `${tag}-${commits.get(tag).slice(0, 7)}`
  const [version] = run(file, ['--version'], workspace, `${file} does not say its version`).split('\n')
  if (version !== want) throw new Error(`${name} of ${project} ${tag} does not say that it is ${want}`)
  console.log(`This is ${project} ${version}`)
  return file
}

async function start(dir) {
  if (process.platform !== 'linux' || !['x64', 'arm64'].includes(process.arch)) {
    throw new Error('this needs a runner with Linux on amd64 or arm64')
  }
  const args = lines('args')
  const ready = input('ready') && new RegExp(input('ready'))
  if (args.length > 0 && !ready) throw new Error('ready: say which line of the program tells that it is ready')
  const within = Number(input('ready-within'))
  if (!(within > 0)) throw new Error(`ready-within: '${input('ready-within')}' is no number of seconds`)
  const program = input('program') ? path.resolve(workspace, input('program')) :
    released(input('repository'), input('version'), dir)
  save('GITHUB_OUTPUT', 'program', program)
  save('GITHUB_OUTPUT', 'dir', dir)
  if (!ready) return

  const file = name => path.join(dir, name)
  const child = spawn(program, args, {
    cwd: workspace, detached: true, env: { ...process.env, RUN_RELEASE_DIR: dir },
    stdio: ['ignore', fs.openSync(file('stdout'), 'w'), fs.openSync(file('stderr'), 'w')],
  })
  let ended
  child.once('exit', (code, signal) => { ended = code ?? signal })
  child.once('error', error => { ended = error.code })
  fs.writeFileSync(file('pid'), `${child.pid ?? ''}`)
  for (const since = Date.now(); ; await sleep(50)) {
    const line = read(file('stdout')).split('\n').slice(0, -1).find(line => ready.test(line))
    if (ended !== undefined) throw new Error(`${project} ended with ${ended}: ${read(file('stderr')).trim().split('\n').at(-1)}`)
    if (line !== undefined) {
      save('GITHUB_OUTPUT', 'ready', line)
      break
    }
    if (Date.now() - since > within * 1000) throw new Error(`${project} was not ready within ${within} s`)
  }
  child.unref()
}

// The program, and every process that was started from it with its environment, whatever group or session that is in.
const processes = dir => fs.readdirSync('/proc').filter(pid => {
  try {
    return /^\d+$/.test(pid) && fs.readFileSync(`/proc/${pid}/environ`, 'utf8').split('\0').includes(`RUN_RELEASE_DIR=${dir}`)
  } catch {
    return false // it ended meanwhile, or is of another user
  }
}).map(Number)

function signal(pid, name) {
  try {
    process.kill(pid, name)
  } catch (error) {
    if (error.code !== 'ESRCH') throw error
  }
}

async function gone(dir) {
  for (const since = Date.now(); processes(dir).length > 0; await sleep(50)) {
    if (Date.now() - since > ENDED_WITHIN) return false
  }
  return true
}

function show(who, file) {
  // What is logged may look like a command to GitHub.
  const resume = randomBytes(16).toString('hex')
  console.log(`::group::What ${who} logged\n::stop-commands::${resume}`)
  console.log(read(file).split('\n').slice(-500).join('\n').trim() || '(nothing)')
  console.log(`::${resume}::\n::endgroup::`)
}

async function end(dir) {
  const pid = Number(read(path.join(dir, 'pid')))
  const running = processes(dir)
  if (pid && !running.includes(pid) && process.env.STATE_started) say('warning', `${project} ended before the job did`)
  // The program ends what it started. If it is no more, nobody else tells them.
  for (const one of running.includes(pid) ? [pid] : running) signal(one, 'SIGTERM')
  if (!await gone(dir)) {
    for (const left of processes(dir)) signal(left, 'SIGKILL')
    if (!await gone(dir)) throw new Error(`${project} does not end`)
  }
  if (pid) {
    show(project, path.join(dir, 'stderr'))
    for (const name of fs.globSync(lines('logs'), { cwd: dir }).sort()) {
      if (read(path.join(dir, name))) show(path.basename(name, '.log'), path.join(dir, name))
    }
  }
  fs.rmSync(dir, { recursive: true })
}

async function main() {
  process.umask(0o077)
  if (process.env.STATE_started) {
    if (fs.existsSync(process.env.STATE_dir ?? '')) await end(process.env.STATE_dir)
    return
  }
  save('GITHUB_STATE', 'started', 'yes')
  // What is in it is removed, so it must not be a directory of the workspace.
  if (input('dir') && path.dirname(path.resolve(input('dir'))) !== path.resolve(temp)) {
    throw new Error(`dir: '${input('dir')}' is not directly in the temporary directory of the runner`)
  }
  const dir = input('dir') ? path.resolve(input('dir')) : fs.mkdtempSync(path.join(temp, `${project}-`))
  save('GITHUB_STATE', 'dir', dir)
  try {
    await start(dir)
  } catch (error) {
    say('error', error.message)
    process.exitCode = 1
    await end(dir)
  }
}

main().catch(error => {
  say('error', error.message)
  process.exitCode = 1
})
