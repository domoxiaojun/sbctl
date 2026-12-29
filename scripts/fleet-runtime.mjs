import { spawn } from 'node:child_process'
import dgram from 'node:dgram'
import { once } from 'node:events'
import http from 'node:http'
import net from 'node:net'
import { setTimeout as sleep } from 'node:timers/promises'

export const loopback = '127.0.0.1'
export const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('SBCTL_')))

export async function listen(server) {
  server.listen(0, loopback)
  await once(server, 'listening')
  return server.address().port
}
export async function port() {
  const server = net.createServer()
  const number = await listen(server)
  await new Promise(resolve => server.close(resolve))
  return number
}
export async function udpPort() {
  const socket = dgram.createSocket('udp4')
  socket.bind(0, loopback)
  await once(socket, 'listening')
  const number = socket.address().port
  await new Promise(resolve => socket.close(resolve))
  return number
}

export function fleetRuntime(dir) {
  const children = new Set()
  let relayEnabled = true
  let relayPort
  const channels = new Set()
  const relay = net.createServer(peer => {
    if (!relayEnabled) { peer.destroy(); return }
    const upstream = net.connect(relayPort, loopback)
    channels.add(peer)
    const close = () => { peer.destroy(); upstream.destroy(); channels.delete(peer) }
    peer.on('error', close).on('close', close)
    upstream.on('error', close).on('close', close)
    peer.pipe(upstream).pipe(peer)
  })
  const responseBody = Buffer.alloc(8192, 'a')
  const deliveredRequests = new Set()
  const heldTransfers = new Map()
  const routedHost = 'fleet-smoke.invalid'
  const origin = http.createServer((req, res) => {
    deliveredRequests.add(req.url)
    res.setHeader('Connection', 'close')
    if (req.url.startsWith('/sample-')) {
      res.write(responseBody)
      const stream = setInterval(() => res.write(responseBody), 250)
      heldTransfers.set(req.url, () => res.end())
      res.on('close', () => { clearInterval(stream); heldTransfers.delete(req.url) })
    } else {
      res.end(responseBody)
    }
  })
  function run(binary, argv, env = {}) {
    const child = spawn(binary, argv, { cwd: dir, env: { ...cleanEnv, ...env }, stdio: 'ignore' })
    children.add(child)
    return child
  }
  async function stop(child) {
    if (child.exitCode === null && child.signalCode === null) {
      const closed = once(child, 'close')
      child.kill('SIGTERM')
      const force = setTimeout(() => child.kill('SIGKILL'), 8000)
      try { await closed } finally { clearTimeout(force) }
    }
    children.delete(child)
  }
  async function until(label, check, timeout = 60000, interval = 250) {
    const deadline = Date.now() + timeout
    do {
      for (const child of children) {
        if (child.exitCode !== null || child.signalCode !== null) throw Error(`${path.basename(child.spawnfile)} exited during ${label}`)
      }
      const value = await check()
      if (value) return value
      await sleep(interval)
    } while (Date.now() < deadline)
    throw Error(`Timed out waiting for ${label}`)
  }
  return {
    children, relay, channels, origin, responseBody, deliveredRequests, heldTransfers, routedHost,
    run, stop, until,
    setRelayPort(port) { relayPort = port },
    setRelayEnabled(enabled) { relayEnabled = enabled },
  }
}
