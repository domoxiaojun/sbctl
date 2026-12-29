import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'

export function useCommandSearch(open: boolean, debouncedQ: string) {
  const nodesQuery = useQuery({
    queryKey: ['command-palette-nodes'],
    queryFn: ({ signal }) => api.nodes({ page: 1, page_size: 50 }, signal),
    enabled: open,
    staleTime: 30_000,
  })
  const usersQuery = useQuery({
    queryKey: ['command-palette-users'],
    queryFn: ({ signal }) => api.users({ page: 1, page_size: 50, archived: 'false' }, signal),
    enabled: open,
    staleTime: 30_000,
  })
  // Remote server search when total exceeds 50 or user types a query not in the first page.
  const needRemoteNodes = open && debouncedQ.length > 0 && (nodesQuery.data?.total ?? 0) > 50
  const needRemoteUsers = open && debouncedQ.length > 0 && (usersQuery.data?.total ?? 0) > 50
  const remoteNodesQuery = useQuery({
    queryKey: ['command-palette-nodes-q', debouncedQ],
    queryFn: ({ signal }) => api.nodes({ q: debouncedQ, page: 1, page_size: 20 }, signal),
    enabled: needRemoteNodes,
    staleTime: 15_000,
  })
  const remoteUsersQuery = useQuery({
    queryKey: ['command-palette-users-q', debouncedQ],
    queryFn: ({ signal }) => api.users({ q: debouncedQ, page: 1, page_size: 20, archived: 'false' }, signal),
    enabled: needRemoteUsers,
    staleTime: 15_000,
  })

  const mergedNodes = useMemo(() => {
    const map = new Map((nodesQuery.data?.items ?? []).map(n => [n.id, n]))
    for (const n of remoteNodesQuery.data?.items ?? []) map.set(n.id, n)
    return [...map.values()]
  }, [nodesQuery.data?.items, remoteNodesQuery.data?.items])

  const mergedUsers = useMemo(() => {
    const map = new Map((usersQuery.data?.items ?? []).map(u => [u.id, u]))
    for (const u of remoteUsersQuery.data?.items ?? []) map.set(u.id, u)
    return [...map.values()]
  }, [usersQuery.data?.items, remoteUsersQuery.data?.items])

  return { mergedNodes, mergedUsers, nodesQuery, usersQuery, remoteNodesQuery, remoteUsersQuery }
}
