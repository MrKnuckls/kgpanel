-- kg_resources - KGPanel <-> FXServer bridge.
--
-- Why this exists: KGPanel runs game servers in containers created without
-- stdin, so there is no way to type a console command into a running server.
-- This resource exposes the live resource list and start/stop/restart over the
-- game's HTTP port instead, which the panel calls.
--
-- Endpoints (every one requires ?token=<contents of token.txt>):
--   GET /kg_resources/list                       -> { ok, count, resources:[{name,state}] }
--   GET /kg_resources/action?action=&name=       -> { ok, action, name }
--   GET /kg_resources/{start|stop|restart}?name= -> shorthand for the above
--
-- The token lives in token.txt next to this file; the panel reads the same
-- file through the node's file API, so the two can never drift.
--
-- Nothing here is server-specific: the list comes from the running server's own
-- registry, so it works with any resource set, any profile layout, and any
-- framework (QBCore, ESX, vRP, or plain cfx resources).

local RES = GetCurrentResourceName()

local TOKEN = ""
do
    local raw = LoadResourceFile(RES, "token.txt") or ""
    TOKEN = (raw:gsub("%s+$", ""))
end

-- ---------- minimal JSON encoder (FiveM server Lua has no json lib) ----------

local function escStr(s)
    s = tostring(s)
    return (s:gsub('[%c"\\]', function(c)
        if c == '"' then return '\\"' end
        if c == '\\' then return '\\\\' end
        if c == '\n' then return '\\n' end
        if c == '\r' then return '\\r' end
        if c == '\t' then return '\\t' end
        return string.format('\\u%04x', string.byte(c))
    end))
end

local function encode(v)
    local t = type(v)
    if t == 'nil' then return 'null' end
    if t == 'boolean' then return v and 'true' or 'false' end
    if t == 'number' then return tostring(v) end
    if t == 'string' then return '"' .. escStr(v) .. '"' end
    if t == 'table' then
        local n = #v
        if n > 0 then
            local parts = {}
            for i = 1, n do parts[i] = encode(v[i]) end
            return '[' .. table.concat(parts, ',') .. ']'
        end
        local parts = {}
        for k, val in pairs(v) do
            parts[#parts + 1] = '"' .. escStr(k) .. '":' .. encode(val)
        end
        return '{' .. table.concat(parts, ',') .. '}'
    end
    return 'null'
end

-- ---------- resource inspection ----------

-- Every resource the server knows about, whatever its state. GetNumResources()
-- and GetResourceByFindIndex() come from the server's own registry, so this
-- needs no knowledge of the layout on disk.
local function resourcesList()
    local out = {}
    local n = GetNumResources()
    for i = 0, n - 1 do
        local name = GetResourceByFindIndex(i)
        if name and name ~= '' then
            out[#out + 1] = {
                name = name,
                state = GetResourceState(name) or 'unknown',
            }
        end
    end
    table.sort(out, function(a, b) return a.name < b.name end)
    return out
end

-- Resource names are restricted to what FiveM itself allows, which also makes
-- command injection impossible: no spaces, quotes, semicolons or newlines can
-- reach ExecuteCommand.
local VALID_NAME = '^[%w_%-%.]+$'

local function doAction(action, name)
    if not name or name == '' then return false, 'name is required' end
    if #name > 200 then return false, 'resource name too long' end
    if not name:match(VALID_NAME) then return false, 'invalid resource name' end
    if GetResourceState(name) == 'missing' then return false, 'no such resource: ' .. name end
    if action == 'restart' then
        ExecuteCommand('restart ' .. name)
    elseif action == 'stop' then
        ExecuteCommand('stop ' .. name)
    elseif action == 'start' then
        ExecuteCommand('ensure ' .. name)
    else
        return false, 'action must be start|stop|restart'
    end
    return true
end

-- ---------- HTTP ----------

local function parseQuery(q)
    local t = {}
    for k, v in string.gmatch(q or '', '([^&=?#]+)=([^&=]*)') do
        t[k] = v
    end
    return t
end

AddEventHandler('onResourceStart', function(r)
    if r == RES then
        print(('[kg_resources] bridge up - token %s'):format(TOKEN ~= '' and 'set' or 'MISSING'))
    end
end)

SetHttpHandler(function(req, res)
    local path = req.path or '/'
    local qs = ''
    local i = path:find('?', 1, true)
    if i then
        qs = path:sub(i + 1)
        path = path:sub(1, i - 1)
    end

    -- strip the /<resourceName> prefix the server leaves on the path
    local prefix = '/' .. RES
    if path:sub(1, #prefix) == prefix then
        path = path:sub(#prefix + 1)
    end
    if path == '' then path = '/' end

    local q = parseQuery(qs)

    if TOKEN == '' or q.token ~= TOKEN then
        res.send(encode({ ok = false, error = 'unauthorized' }))
        return
    end

    if path == '/list' then
        local list = resourcesList()
        res.send(encode({
            ok = true,
            count = #list,
            resources = list,
        }))
        return
    end

    if path == '/action' or path == '/start' or path == '/stop' or path == '/restart' then
        local action = q.action or path:sub(2)
        local ok, err = doAction(action, q.name)
        if not ok then
            res.send(encode({ ok = false, error = err }))
            return
        end
        res.send(encode({ ok = true, action = action, name = q.name }))
        return
    end

    res.send(encode({ ok = false, error = 'unknown path ' .. path }))
end)
