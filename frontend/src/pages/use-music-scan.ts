import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { targetApi } from '@/api/services'

export function useMusicScan(id: number, enabled: boolean) {
  const client = useQueryClient()
  const key = ['music-scan', id]
  const latest = useQuery({
    queryKey: key, queryFn: () => targetApi.musicLatestScan(id), enabled,
    refetchInterval: q => q.state.data?.status === 'running' ? 1000 : false,
  })
  const start = useMutation({
    mutationFn: () => targetApi.musicScan(id),
    onMutate: () => client.cancelQueries({ queryKey: key }),
    onSuccess: scan => client.setQueryData(key, scan),
  })
  return { latest, start }
}
