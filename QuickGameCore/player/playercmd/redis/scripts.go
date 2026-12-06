package redis

import "github.com/redis/go-redis/v9"

// 所有脚本只在最后执行不可逆写操作；对容量、Lease 与 pending 状态的校验必须先完成。
var (
	admitScript = redis.NewScript(`
if redis.call('XLEN', KEYS[1]) >= tonumber(ARGV[1]) then return { 'BUSY' } end
local id = redis.call('XADD', KEYS[1], '*', 'payload', ARGV[2])
return { 'OK', id }
`)

	registerLeaseScript = redis.NewScript(`
local pending = redis.call('XPENDING', KEYS[1], ARGV[1], ARGV[2], ARGV[2], 1)
if #pending == 0 or pending[1][2] ~= ARGV[3] then return { 'STALE' } end
if ARGV[6] == '1' and tonumber(pending[1][4]) ~= 1 then return { 'STALE' } end
local nextAt = tonumber(redis.call('HGET', KEYS[2], 'n:' .. ARGV[2]) or '0')
if nextAt > tonumber(ARGV[4]) then
  redis.call('XCLAIM', KEYS[1], ARGV[1], 'retry-wait', '0', ARGV[2], 'IDLE', ARGV[5], 'JUSTID')
  redis.call('HSET', KEYS[2], 'o:' .. ARGV[2], 'retry-wait')
  return { 'NOT_DUE' }
end
local attempt = redis.call('HINCRBY', KEYS[2], 'c:' .. ARGV[2], 1)
local lease = tostring(attempt) .. '|' .. ARGV[3]
redis.call('HSET', KEYS[2], 'a:' .. ARGV[2], attempt, 'l:' .. ARGV[2], lease, 'o:' .. ARGV[2], ARGV[3])
return { 'OK', tostring(attempt), lease }
`)

	completeScript = redis.NewScript(`
local pending = redis.call('XPENDING', KEYS[1], ARGV[1], ARGV[2], ARGV[2], 1)
if #pending == 0 or pending[1][2] ~= ARGV[4] then return { 'STALE' } end
if redis.call('HGET', KEYS[2], 'a:' .. ARGV[2]) ~= ARGV[3] or redis.call('HGET', KEYS[2], 'l:' .. ARGV[2]) ~= ARGV[5] then return { 'STALE' } end
redis.call('XACK', KEYS[1], ARGV[1], ARGV[2])
redis.call('XDEL', KEYS[1], ARGV[2])
redis.call('HDEL', KEYS[2], 'c:' .. ARGV[2], 'a:' .. ARGV[2], 'l:' .. ARGV[2], 'o:' .. ARGV[2], 'n:' .. ARGV[2], 'e:' .. ARGV[2])
return { 'OK' }
`)

	retryScript = redis.NewScript(`
local pending = redis.call('XPENDING', KEYS[1], ARGV[1], ARGV[2], ARGV[2], 1)
if #pending == 0 or pending[1][2] ~= ARGV[4] then return { 'STALE' } end
if redis.call('HGET', KEYS[2], 'a:' .. ARGV[2]) ~= ARGV[3] or redis.call('HGET', KEYS[2], 'l:' .. ARGV[2]) ~= ARGV[5] then return { 'STALE' } end
redis.call('HSET', KEYS[2], 'n:' .. ARGV[2], ARGV[6], 'e:' .. ARGV[2], ARGV[7], 'o:' .. ARGV[2], 'retry-wait')
redis.call('HDEL', KEYS[2], 'a:' .. ARGV[2], 'l:' .. ARGV[2])
redis.call('XCLAIM', KEYS[1], ARGV[1], 'retry-wait', '0', ARGV[2], 'IDLE', ARGV[8], 'JUSTID')
return { 'OK' }
`)

	failScript = redis.NewScript(`
local pending = redis.call('XPENDING', KEYS[1], ARGV[1], ARGV[2], ARGV[2], 1)
if #pending == 0 or pending[1][2] ~= ARGV[4] then return { 'STALE' } end
if redis.call('HGET', KEYS[2], 'a:' .. ARGV[2]) ~= ARGV[3] or redis.call('HGET', KEYS[2], 'l:' .. ARGV[2]) ~= ARGV[5] then return { 'STALE' } end
if redis.call('XLEN', KEYS[3]) >= tonumber(ARGV[6]) then return { 'BUSY' } end
redis.call('XADD', KEYS[3], '*', 'source_id', ARGV[2], 'payload', ARGV[7], 'reason', ARGV[8])
redis.call('XACK', KEYS[1], ARGV[1], ARGV[2])
redis.call('XDEL', KEYS[1], ARGV[2])
redis.call('HDEL', KEYS[2], 'c:' .. ARGV[2], 'a:' .. ARGV[2], 'l:' .. ARGV[2], 'o:' .. ARGV[2], 'n:' .. ARGV[2], 'e:' .. ARGV[2])
return { 'OK' }
`)

	setCursorScript = redis.NewScript(`
redis.call('HSET', KEYS[1], 'recover-cursor', ARGV[1])
return 1
`)
)
