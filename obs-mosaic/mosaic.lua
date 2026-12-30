local obs = obslua
local MIN, DEFAULT, MAX = 4, 32, 256

local shader = [[
uniform float4x4 ViewProj;
uniform texture2d image;
uniform float2 resolution;
uniform float blockSize;

sampler_state pixelSampler {
    Filter = Linear;
    AddressU = Clamp;
    AddressV = Clamp;
};

struct Vertex {
    float4 pos : POSITION;
    float2 uv  : TEXCOORD0;
};

Vertex VSDefault(Vertex v)
{
    v.pos = mul(float4(v.pos.xyz, 1.0), ViewProj);
    return v;
}

float4 PSMosaic(Vertex v) : TARGET
{
    float2 origin = floor(v.uv * resolution / blockSize) * blockSize;
    float2 extent = min(float2(blockSize, blockSize), resolution - origin);
    float2 lo = (origin + extent * 0.25) / resolution;
    float2 hi = (origin + extent * 0.75) / resolution;
    return (image.Sample(pixelSampler, lo)
          + image.Sample(pixelSampler, float2(hi.x, lo.y))
          + image.Sample(pixelSampler, float2(lo.x, hi.y))
          + image.Sample(pixelSampler, hi)) * 0.25;
}

technique Draw
{
    pass
    {
        vertex_shader = VSDefault(v);
        pixel_shader  = PSMosaic(v);
    }
}
]]

local filter = {
    id = "obs_mosaic_full_frame",
    type = obs.OBS_SOURCE_TYPE_FILTER,
    output_flags = obs.OBS_SOURCE_VIDEO,
}

function filter.get_name()
    return "马赛克"
end

function filter.get_defaults(settings)
    obs.obs_data_set_default_int(settings, "size", DEFAULT)
end

function filter.get_properties()
    local props = obs.obs_properties_create()
    obs.obs_properties_add_int_slider(props, "size", "粗细", MIN, MAX, 1)
    return props
end

function filter.update(data, settings)
    data.size = math.max(MIN, math.min(MAX, obs.obs_data_get_int(settings, "size")))
end

function filter.create(settings, source)
    local data = { source = source, resolution = obs.vec2() }
    filter.update(data, settings)
    obs.obs_enter_graphics()
    data.effect = obs.gs_effect_create(shader, "mosaic.effect", nil)
    if data.effect then
        data.resolution_param = obs.gs_effect_get_param_by_name(data.effect, "resolution")
        data.size_param = obs.gs_effect_get_param_by_name(data.effect, "blockSize")
    end
    obs.obs_leave_graphics()
    return data
end

function filter.destroy(data)
    if data.effect then
        obs.obs_enter_graphics()
        obs.gs_effect_destroy(data.effect)
        obs.obs_leave_graphics()
    end
end

function filter.get_width(data)
    local target = obs.obs_filter_get_target(data.source)
    return target and obs.obs_source_get_base_width(target) or 0
end

function filter.get_height(data)
    local target = obs.obs_filter_get_target(data.source)
    return target and obs.obs_source_get_base_height(target) or 0
end

function filter.video_render(data)
    -- Never pass through the original frame if the shader failed to load.
    if not data.effect then return end
    local w, h = filter.get_width(data), filter.get_height(data)
    if w == 0 or h == 0 then return end
    if not obs.obs_source_process_filter_begin(data.source, obs.GS_RGBA, obs.OBS_NO_DIRECT_RENDERING) then
        return
    end

    obs.vec2_set(data.resolution, w, h)
    obs.gs_effect_set_vec2(data.resolution_param, data.resolution)
    obs.gs_effect_set_float(data.size_param, data.size)
    obs.obs_source_process_filter_end(data.source, data.effect, w, h)
end

obs.obs_register_source(filter)
