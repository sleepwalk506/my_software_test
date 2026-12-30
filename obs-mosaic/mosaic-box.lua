local obs = obslua
local bit = require("bit")
local WIDTH, HEIGHT = 320, 180
local MIN, DEFAULT, MAX = 4, 16, 256

local shader = [[
uniform float4x4 ViewProj;
uniform texture2d image;
uniform float4 region;
uniform float4 axes;
uniform float4 grid;

sampler_state pixelSampler {
    Filter = Linear;
    AddressU = Clamp;
    AddressV = Clamp;
};

struct Vertex {
    float4 pos : POSITION;
    float2 uv  : TEXCOORD0;
};

Vertex VSBox(Vertex v)
{
    v.pos = mul(float4(v.pos.xyz, 1.0), ViewProj);
    v.uv = region.xy + axes.xy * v.uv.x + axes.zw * v.uv.y;
    return v;
}

float4 PSBox(Vertex v) : TARGET
{
    float2 pixel = clamp(floor(v.uv) + 0.5, float2(0.5, 0.5), region.zw - 0.5);
    float2 cell = floor(pixel / grid.xy);
    float2 tap = min(float2(0.25, 0.25), 0.5 - 0.5 / grid.xy);
    float2 lo = (cell + 0.5 - tap) * grid.zw;
    float2 hi = (cell + 0.5 + tap) * grid.zw;
    float4 sum = image.Sample(pixelSampler, lo)
               + image.Sample(pixelSampler, float2(hi.x, lo.y))
               + image.Sample(pixelSampler, float2(lo.x, hi.y))
               + image.Sample(pixelSampler, hi);
    return float4(sum.rgb * 0.25, 1.0);
}

technique Draw
{
    pass
    {
        vertex_shader = VSBox(v);
        pixel_shader  = PSBox(v);
    }
}
]]

local box = {
    id = "obs_mosaic_box",
    type = obs.OBS_SOURCE_TYPE_INPUT,
    output_flags = bit.bor(obs.OBS_SOURCE_VIDEO, obs.OBS_SOURCE_CUSTOM_DRAW),
}

function box.get_name() return "马赛克框" end
function box.get_width() return WIDTH end
function box.get_height() return HEIGHT end

function box.get_defaults(settings)
    obs.obs_data_set_default_int(settings, "size", DEFAULT)
end

function box.get_properties()
    local props = obs.obs_properties_create()
    obs.obs_properties_add_int_slider(props, "size", "粗细", MIN, MAX, 1)
    return props
end

function box.update(data, settings)
    data.size = math.max(MIN, math.min(MAX, obs.obs_data_get_int(settings, "size")))
end

function box.create(settings)
    local data = {
        transform = obs.matrix4(), region = obs.vec4(),
        axes = obs.vec4(), grid = obs.vec4(),
    }
    box.update(data, settings)
    obs.obs_enter_graphics()
    data.effect = obs.gs_effect_create(shader, "mosaic-box.effect", nil)
    if data.effect then
        for _, name in ipairs({"image", "region", "axes", "grid"}) do
            data[name .. "_param"] = obs.gs_effect_get_param_by_name(data.effect, name)
        end
    end
    obs.obs_leave_graphics()
    return data
end

function box.destroy(data)
    obs.obs_enter_graphics()
    if data.texture then obs.gs_texture_destroy(data.texture) end
    if data.effect then obs.gs_effect_destroy(data.effect) end
    obs.obs_leave_graphics()
end

-- Some previews render straight to a window, with no readable scene texture.
local function cover()
    local effect = obs.obs_get_base_effect(obs.OBS_EFFECT_SOLID)
    obs.gs_effect_set_color(obs.gs_effect_get_param_by_name(effect, "color"), 0xff000000)
    while obs.gs_effect_loop(effect, "Solid") do
        obs.gs_draw_sprite(nil, 0, WIDTH, HEIGHT)
    end
end

-- Reuse the GPU copy while moving and during small changes in size.
local function reserve(data, w, h, format)
    local tw, th = math.ceil(w / 64) * 64, math.ceil(h / 64) * 64
    if data.texture and data.tw == tw and data.th == th and data.format == format then
        return true
    end
    if data.texture then obs.gs_texture_destroy(data.texture) end
    data.texture = obs.gs_texture_create(tw, th, format, 1, nil, 0)
    data.tw, data.th, data.format = tw, th, format
    return data.texture ~= nil
end

local function bounds(start, dx, dy, limit)
    -- Match pixel centers, including small rounding errors in OBS's scale.
    local first = math.floor(start + math.min(0, dx) + math.min(0, dy) + 0.5)
    local last = math.floor(start + math.max(0, dx) + math.max(0, dy) + 0.5)
    return math.max(0, first), math.min(limit, last)
end

function box.video_render(data)
    local target = obs.gs_get_render_target()
    if not target or not data.effect then return cover() end

    -- The current scene transform already includes drag, stretch and rotation.
    local m = data.transform
    obs.gs_matrix_get(m)
    local xx, xy = m.x.x * WIDTH, m.x.y * WIDTH
    local yx, yy = m.y.x * HEIGHT, m.y.y * HEIGHT
    local left, right = bounds(m.t.x, xx, yx, obs.gs_texture_get_width(target))
    local top, bottom = bounds(m.t.y, xy, yy, obs.gs_texture_get_height(target))
    local w, h = right - left, bottom - top
    if w <= 0 or h <= 0 then return end
    if not reserve(data, w, h, obs.gs_texture_get_color_format(target)) then
        return cover()
    end
    obs.gs_copy_texture_region(data.texture, 0, 0, target, left, top, w, h)

    -- Spread the last partial cell across the grid to avoid thin unmasked edges.
    local bw = w / math.max(1, math.floor(w / data.size + 0.5))
    local bh = h / math.max(1, math.floor(h / data.size + 0.5))
    obs.vec4_set(data.region, m.t.x - left, m.t.y - top, w, h)
    obs.vec4_set(data.axes, xx, xy, yx, yy)
    obs.vec4_set(data.grid, bw, bh, bw / data.tw, bh / data.th)
    obs.gs_effect_set_vec4(data.region_param, data.region)
    obs.gs_effect_set_vec4(data.axes_param, data.axes)
    obs.gs_effect_set_vec4(data.grid_param, data.grid)
    obs.gs_effect_set_texture(data.image_param, data.texture)
    while obs.gs_effect_loop(data.effect, "Draw") do
        obs.gs_draw_sprite(data.texture, 0, WIDTH, HEIGHT)
    end
end

obs.obs_register_source(box)
