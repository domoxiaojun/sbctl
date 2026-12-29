import { spawn } from 'node:child_process'
import { once } from 'node:events'
import net from 'node:net'
import { setTimeout as sleep } from 'node:timers/promises'

const loopback = '127.0.0.1'

export async function addresses() {
  // Reserve all ports at once to ensure they are distinct.
  const sockets = Array.from({ length: 3 }, () => net.createServer().listen(0, loopback))
  try {
    await Promise.all(sockets.map(socket => once(socket, 'listening')))
    return sockets.map(socket => `${loopback}:${socket.address().port}`)
  } finally {
    await Promise.all(sockets.map(socket => new Promise(resolve => socket.close(resolve))))
  }
}

export function createServices(dir, bin) {
  const children = []
  const agents = []

  function supervise(args, env, executable = bin) {
    const child = spawn(executable, args, { cwd: dir, env, stdio: ['ignore', 'ignore', 'pipe'] })
    const proc = { child, service: args[0], failure: null }
    // The test never prints request bodies, keys, tokens or subscription URLs.
    child.stderr.resume()
    child.on('error', error => { proc.failure = error.code ?? 'spawn error' })
    children.push(proc)
  }

  async function until(label, test, timeout = 45000) {
    const deadline = Date.now() + timeout
    do {
      for (const { child, service, failure } of children) {
        if (failure || child.exitCode !== null || child.signalCode !== null) {
          throw Error(`${service} stopped during ${label}: ${failure ?? child.exitCode ?? child.signalCode}`)
        }
      }
      for (const agent of agents) if (agent.failure) throw agent.failure
      const result = await test()
      if (result) return result
      await sleep(200)
    } while (Date.now() < deadline)
    throw Error(`Timed out waiting for ${label}`)
  }

  async function stopServices(browser) {
    for (const agent of agents) agent.stopped = true
    await Promise.all(agents.map(agent => agent.done))
    await browser?.close()
    await Promise.all(children.splice(0).map(async ({ child }) => {
      if (child.pid && child.exitCode === null && child.signalCode === null) {
        const closed = once(child, 'close')
        child.kill('SIGTERM')
        const timer = setTimeout(() => child.kill('SIGKILL'), 5000)
        try { await closed } finally { clearTimeout(timer) }
      }
    }))
    agents.length = 0
  }

  return { agents, supervise, until, stopServices }
}
