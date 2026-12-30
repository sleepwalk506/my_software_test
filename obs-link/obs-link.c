// SPDX-License-Identifier: GPL-2.0-or-later
#include <obs-module.h>
#include <util/platform.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdint.h>
#include <string.h>
#include <stdio.h>

OBS_DECLARE_MODULE()
MODULE_EXPORT const char *obs_module_description(void)
{
    return "OBS Link · 双人连线";
}

#define LINK_ID "obs_link_duo"
#define PORT "18533"
#define QUEUE 8192

struct link {
    obs_source_t *owner, *rx;
    pthread_mutex_t lock;
    pthread_t worker;
    bool joinable;
    atomic_bool cancel, running, tx_stopped, destroying;
    atomic_uint_fast64_t last_rx;
    const char *state;
    char local[16], peer[16], secret[80], scene_id[64], mic_id[64];
    struct obs_audio_info audio;
    size_t channels, head, count;
    float queue[2][QUEUE];
};

static void state(struct link *l, const char *message)
{
    pthread_mutex_lock(&l->lock);
    bool change = !l->state || strcmp(l->state, message);
    l->state = message;
    pthread_mutex_unlock(&l->lock);
    if (change && !atomic_load(&l->cancel) && !atomic_load(&l->destroying))
        obs_source_update_properties(l->owner);
}

static bool private_ip(const char *s)
{
    unsigned a, b, c, d;
    char normal[16];
    if (!s || strlen(s) > 15 || sscanf(s, "%3u.%3u.%3u.%3u", &a, &b, &c, &d) != 4 || a > 255 ||
        b > 255 || c > 255 || d > 255)
        return false;
    snprintf(normal, sizeof normal, "%u.%u.%u.%u", a, b, c, d);
    return !strcmp(s, normal) && (a == 10 || a == 127 || (a == 172 && b >= 16 && b < 32) ||
                                  (a == 192 && b == 168) || (a == 100 && b >= 64 && b <= 127));
}

static bool microphone(obs_source_t *src)
{
    if (!src || obs_source_removed(src))
        return false;
    const char *id = obs_source_get_unversioned_id(src);
    return id && (!strcmp(id, "wasapi_input_capture") || !strcmp(id, "pulse_input_capture") ||
                  !strcmp(id, "coreaudio_input_capture") || !strcmp(id, "alsa_input_capture"));
}

static void check_child(obs_source_t *parent, obs_source_t *child, void *param)
{
    UNUSED_PARAMETER(parent);
    if (!strcmp(obs_source_get_unversioned_id(child), LINK_ID))
        *(bool *)param = true;
}

static bool clean_scene(obs_source_t *scene)
{
    if (!scene || !obs_scene_from_source(scene) || obs_source_removed(scene))
        return false;
    bool found = false;
    obs_source_enum_full_tree(scene, check_child, &found);
    return !found;
}

// A private video-only wrapper excludes returns even during a live scene edit.
struct feed {
    obs_weak_source_t *scene;
};
static const char *feed_name(void *unused)
{
    UNUSED_PARAMETER(unused);
    return "OBS Link feed";
}
static void *feed_create(obs_data_t *s, obs_source_t *src)
{
    UNUSED_PARAMETER(src);
    obs_source_t *scene = obs_get_source_by_uuid(obs_data_get_string(s, "scene"));
    if (!scene)
        return NULL;
    struct feed *f = bzalloc(sizeof *f);
    f->scene = obs_source_get_weak_source(scene);
    obs_source_inc_showing(scene);
    obs_source_release(scene);
    return f;
}
static void feed_destroy(void *data)
{
    struct feed *f = data;
    obs_source_t *scene = obs_weak_source_get_source(f->scene);
    if (scene) {
        obs_source_dec_showing(scene);
        obs_source_release(scene);
    }
    obs_weak_source_release(f->scene);
    bfree(f);
}
static _Thread_local bool sending;
static void feed_render(void *data, gs_effect_t *fx)
{
    UNUSED_PARAMETER(fx);
    struct feed *f = data;
    obs_source_t *scene = obs_weak_source_get_source(f->scene);
    if (!scene)
        return;
    if (!obs_source_removed(scene)) {
        sending = true;
        obs_source_video_render(scene);
        sending = false;
    }
    obs_source_release(scene);
}
static uint32_t feed_w(void *unused)
{
    UNUSED_PARAMETER(unused);
    struct obs_video_info v;
    return obs_get_video_info(&v) ? v.base_width : 0;
}
static uint32_t feed_h(void *unused)
{
    UNUSED_PARAMETER(unused);
    struct obs_video_info v;
    return obs_get_video_info(&v) ? v.base_height : 0;
}
static struct obs_source_info feed_info = {
    .id = "obs_link_clean_feed",
    .type = OBS_SOURCE_TYPE_INPUT,
    .output_flags = OBS_SOURCE_VIDEO | OBS_SOURCE_CUSTOM_DRAW | OBS_SOURCE_CAP_OBSOLETE,
    .get_name = feed_name,
    .create = feed_create,
    .destroy = feed_destroy,
    .get_width = feed_w,
    .get_height = feed_h,
    .video_render = feed_render,
};

// The encoder reads only this bounded microphone FIFO, never the program mix.
static void capture_mic(void *ctx, obs_source_t *src, const struct audio_data *in, bool muted)
{
    struct link *l = ctx;
    float gain = obs_source_get_volume(src);
    pthread_mutex_lock(&l->lock);
    if (muted || gain <= 0 || atomic_load(&l->cancel)) {
        l->head = l->count = 0;
    } else {
        for (size_t i = 0; i < in->frames; ++i) {
            if (l->count == QUEUE) {
                l->head = (l->head + 1) % QUEUE;
                --l->count;
            }
            size_t pos = (l->head + l->count++) % QUEUE;
            for (size_t ch = 0; ch < l->channels; ++ch)
                l->queue[ch][pos] = in->data[ch] ? ((const float *)in->data[ch])[i] * gain : 0;
        }
    }
    pthread_mutex_unlock(&l->lock);
}

static bool mix_mic(void *ctx, uint64_t start, uint64_t end, uint64_t *ts, uint32_t active,
                    struct audio_output_data *mix)
{
    UNUSED_PARAMETER(end);
    struct link *l = ctx;
    *ts = start;
    pthread_mutex_lock(&l->lock);
    size_t n = l->count < AUDIO_OUTPUT_FRAMES ? l->count : AUDIO_OUTPUT_FRAMES;
    if ((active & 1) && !atomic_load(&l->cancel))
        for (size_t ch = 0; ch < l->channels; ++ch)
            for (size_t i = 0; i < n; ++i)
                mix[0].data[ch][i] = l->queue[ch][(l->head + i) % QUEUE];
    l->head = (l->head + n) % QUEUE;
    l->count -= n;
    pthread_mutex_unlock(&l->lock);
    return true;
}

static void receive_audio(void *ctx, obs_source_t *src, const struct audio_data *in, bool muted)
{
    UNUSED_PARAMETER(src);
    struct link *l = ctx;
    if (muted || atomic_load(&l->cancel))
        return;
    atomic_store(&l->last_rx, os_gettime_ns());
    struct obs_source_audio a = {.frames = in->frames,
                                 .timestamp = in->timestamp,
                                 .format = AUDIO_FORMAT_FLOAT_PLANAR,
                                 .samples_per_sec = l->audio.samples_per_sec,
                                 .speakers = l->audio.speakers};
    for (size_t ch = 0; ch < l->channels; ++ch)
        a.data[ch] = in->data[ch];
    obs_source_output_audio(l->owner, &a);
}

static obs_source_t *receiver(struct link *l)
{
    char url[256], options[256];
    snprintf(
        url, sizeof url,
        "srt://%s:" PORT
        "?mode=listener&latency=65000&listen_timeout=4000000&timeout=3000000&enforced_encryption=1",
        l->local);
    snprintf(options, sizeof options,
             "passphrase=%s probesize=32768 analyzeduration=40000 flags=low_delay", l->secret);
    obs_data_t *s = obs_data_create();
    obs_data_set_bool(s, "is_local_file", false);
    obs_data_set_bool(s, "restart_on_activate", false);
    obs_data_set_bool(s, "close_when_inactive", false);
    obs_data_set_bool(s, "log_changes", false);
    obs_data_set_int(s, "reconnect_delay_sec", 1);
    obs_data_set_int(s, "buffering_mb", 1);
    obs_data_set_string(s, "input", url);
    obs_data_set_string(s, "input_format", "mpegts");
    obs_data_set_string(s, "ffmpeg_options", options);
    obs_source_t *rx = obs_source_create_private("ffmpeg_source", "Link RX", s);
    obs_data_release(s);
    if (rx) {
        obs_source_set_audio_mixers(rx, 0);
        obs_source_add_audio_capture_callback(rx, receive_audio, l);
        obs_source_inc_showing(rx);
    }
    return rx;
}

static obs_service_t *service(struct link *l)
{
    char url[256];
    snprintf(url, sizeof url,
             "srt://%s:" PORT
             "?mode=caller&latency=65000&connect_timeout=1500&enforced_encryption=1&pbkeylen=16",
             l->peer);
    obs_data_t *s = obs_data_create();
    obs_data_set_string(s, "server", url);
    obs_data_set_bool(s, "use_auth", true);
    obs_data_set_string(s, "password", l->secret);
    obs_service_t *svc = obs_service_create_private("rtmp_custom", "Link SRT", s);
    obs_data_release(s);
    return svc;
}

static void stopped(void *ctx, calldata_t *args)
{
    UNUSED_PARAMETER(args);
    struct link *l = ctx;
    atomic_store(&l->tx_stopped, true);
}

static void *session(void *ctx)
{
    struct link *l = ctx;
    obs_source_t *scene = obs_get_source_by_uuid(l->scene_id);
    obs_source_t *mic = obs_get_source_by_uuid(l->mic_id);
    obs_source_t *rx = NULL, *feed = NULL;
    obs_view_t *view = NULL;
    video_t *video = NULL;
    audio_t *audio = NULL;
    obs_encoder_t *ve = NULL, *ae = NULL;
    obs_service_t *svc = NULL;
    obs_output_t *out = NULL;
    struct obs_video_info vi;
    const char *error = "未连接";
    bool attached = false;
    if (!clean_scene(scene)) {
        error = "请选择不含连线来源的独立场景";
        goto done;
    }
    if (!microphone(mic)) {
        error = "请选择麦克风输入";
        goto done;
    }
    if (!obs_get_audio_info(&l->audio) || !obs_get_video_info(&vi) ||
        (l->audio.speakers != SPEAKERS_STEREO && l->audio.speakers != SPEAKERS_MONO)) {
        error = "需要单声道或立体声";
        goto done;
    }
    l->channels = get_audio_channels(l->audio.speakers);
    l->head = l->count = 0;
    struct audio_output_info ai = {.name = "Link mic",
                                   .format = AUDIO_FORMAT_FLOAT_PLANAR,
                                   .samples_per_sec = l->audio.samples_per_sec,
                                   .speakers = l->audio.speakers,
                                   .input_callback = mix_mic,
                                   .input_param = l};
    if (audio_output_open(&audio, &ai) != AUDIO_OUTPUT_SUCCESS) {
        error = "无法打开独立音频通道";
        goto done;
    }
    obs_source_add_audio_capture_callback(mic, capture_mic, l);
    obs_source_inc_showing(mic);
    attached = true;
    obs_data_t *s = obs_data_create();
    obs_data_set_string(s, "scene", l->scene_id);
    feed = obs_source_create_private(feed_info.id, "Link TX", s);
    obs_data_release(s);
    view = obs_view_create();
    error = "无法创建场景输出";
    if (!feed || !view)
        goto done;
    obs_view_set_source(view, 0, feed);
    double scale = 960.0 / vi.base_width;
    if (scale > 540.0 / vi.base_height)
        scale = 540.0 / vi.base_height;
    if (scale > 1)
        scale = 1;
    vi.output_width = (uint32_t)(vi.base_width * scale) & ~1u;
    vi.output_height = (uint32_t)(vi.base_height * scale) & ~1u;
    vi.output_format = VIDEO_FORMAT_NV12;
    vi.colorspace = VIDEO_CS_709;
    vi.range = VIDEO_RANGE_PARTIAL;
    vi.gpu_conversion = true;
    video = obs_view_add2(view, &vi);
    if (!video)
        goto done;
    s = obs_data_create();
    obs_data_set_int(s, "bitrate", 1300);
    obs_data_set_int(s, "keyint_sec", 1);
    obs_data_set_string(s, "x264opts", "keyint=12 bframes=0");
    obs_data_set_string(s, "preset", "ultrafast");
    obs_data_set_string(s, "tune", "zerolatency");
    obs_data_set_string(s, "rate_control", "CBR");
    ve = obs_video_encoder_create("obs_x264", "Link video", s, NULL);
    obs_data_release(s);
    s = obs_data_create();
    obs_data_set_int(s, "bitrate", 96);
    ae = obs_audio_encoder_create("ffmpeg_aac", "Link mic", s, 0, NULL);
    obs_data_release(s);
    svc = service(l);
    // Flush each AAC packet instead of batching speech into long PES packets.
    s = obs_data_create();
    obs_data_set_string(s, "muxer_settings", "flush_packets=1 pes_payload_size=256 max_delay=0");
    out = obs_output_create("ffmpeg_mpegts_muxer", "Link SRT", s, NULL);
    obs_data_release(s);
    error = "缺少 OBS 的 x264、AAC 或 SRT 组件";
    if (!ve || !ae || !svc || !out)
        goto done;
    obs_encoder_set_video(ve, video);
    if (vi.fps_num > 30 * vi.fps_den)
        obs_encoder_set_frame_rate_divisor(ve, (vi.fps_num + 30 * vi.fps_den - 1) / (30 * vi.fps_den));
    obs_encoder_set_audio(ae, audio);
    obs_output_set_video_encoder(out, ve);
    obs_output_set_audio_encoder(out, ae, 0);
    obs_output_set_service(out, svc);
    obs_output_set_reconnect_settings(out, 0, 0);
    signal_handler_connect(obs_output_get_signal_handler(out), "stop", stopped, l);
    atomic_store(&l->last_rx, 0);
    rx = receiver(l);
    if (!rx)
        goto done;
    pthread_mutex_lock(&l->lock);
    l->rx = rx;
    pthread_mutex_unlock(&l->lock);
    error = "已断开";
    int retry = 2, ticks = 0;
    atomic_store(&l->tx_stopped, false);
    while (!atomic_load(&l->cancel) && !obs_source_removed(l->owner)) {
        if (!clean_scene(scene) || obs_source_removed(mic)) {
            error = "场景含连线来源或输入已移除，已停止";
            break;
        }
        if (atomic_exchange(&l->tx_stopped, false))
            retry = 12;
        if (retry > 0 && --retry == 0 && !obs_output_start(out))
            retry = 15;
        bool up = obs_output_active(out);
        uint64_t last = atomic_load(&l->last_rx);
        bool down = last && os_gettime_ns() - last < 2000000000ULL && obs_source_get_width(rx) > 0;
        state(l, up ? (down ? "双方已连接" : "已发送，等待对方画面")
                    : (down ? "已接收，正在重试发送" : "等待对方连接"));
        if (up && down)
            ticks = 0;
        else if (++ticks >= 600) {
            error = "连接超时，请检查地址、密钥和防火墙";
            break;
        }
        os_sleep_ms(100);
    }
done:
    pthread_mutex_lock(&l->lock);
    l->rx = NULL;
    pthread_mutex_unlock(&l->lock);
    if (rx) {
        obs_source_remove_audio_capture_callback(rx, receive_audio, l);
        obs_source_dec_showing(rx);
        obs_source_release(rx);
    }
    if (attached) {
        obs_source_remove_audio_capture_callback(mic, capture_mic, l);
        obs_source_dec_showing(mic);
    }
    if (out) {
        signal_handler_disconnect(obs_output_get_signal_handler(out), "stop", stopped, l);
        if (obs_output_active(out))
            obs_output_force_stop(out);
        obs_output_release(out);
    }
    obs_service_release(svc);
    obs_encoder_release(ve);
    obs_encoder_release(ae);
    if (video)
        obs_view_remove(view);
    if (view)
        obs_view_destroy(view);
    obs_source_release(feed);
    if (audio)
        audio_output_close(audio);
    obs_source_release(mic);
    obs_source_release(scene);
    memset(l->secret, 0, sizeof l->secret);
    state(l, error);
    atomic_store(&l->running, false);
    if (!atomic_load(&l->destroying))
        obs_source_update_properties(l->owner);
    return NULL;
}

static const char *name(void *unused)
{
    UNUSED_PARAMETER(unused);
    return "双人连线";
}
static uint32_t width(void *unused)
{
    UNUSED_PARAMETER(unused);
    return 960;
}
static uint32_t height(void *unused)
{
    UNUSED_PARAMETER(unused);
    return 540;
}

static void render(void *data, gs_effect_t *effect)
{
    UNUSED_PARAMETER(effect);
    struct link *l = data;
    if (sending || atomic_load(&l->cancel))
        return;
    pthread_mutex_lock(&l->lock);
    obs_source_t *rx = l->rx ? obs_source_get_ref(l->rx) : NULL;
    pthread_mutex_unlock(&l->lock);
    if (!rx)
        return;
    uint32_t w = obs_source_get_width(rx), h = obs_source_get_height(rx);
    if (w && h) {
        float scale = 960.f / w;
        if (scale > 540.f / h)
            scale = 540.f / h;
        gs_matrix_push();
        gs_matrix_translate3f((960 - w * scale) / 2, (540 - h * scale) / 2, 0);
        gs_matrix_scale3f(scale, scale, 1);
        obs_source_video_render(rx);
        gs_matrix_pop();
    } else {
        obs_source_video_render(rx);
    }
    obs_source_release(rx);
}

static void clear_secret(void *data, obs_data_t *s)
{
    UNUSED_PARAMETER(data);
    obs_data_unset_user_value(s, "secret");
}

static void *create(obs_data_t *settings, obs_source_t *owner)
{
    struct link *l = bzalloc(sizeof *l);
    l->owner = owner;
    pthread_mutex_init(&l->lock, NULL);
    atomic_init(&l->running, false);
    atomic_init(&l->cancel, false);
    atomic_init(&l->tx_stopped, false);
    atomic_init(&l->destroying, false);
    atomic_init(&l->last_rx, 0);
    l->state = "未连接";
    clear_secret(l, settings);
    return l;
}

static void destroy(void *data)
{
    struct link *l = data;
    atomic_store(&l->destroying, true);
    atomic_store(&l->cancel, true);
    if (l->joinable)
        pthread_join(l->worker, NULL);
    pthread_mutex_destroy(&l->lock);
    bfree(l);
}

static bool toggle(obs_properties_t *props, obs_property_t *button, void *data)
{
    UNUSED_PARAMETER(props);
    UNUSED_PARAMETER(button);
    struct link *l = data;
    if (!l)
        return false;
    if (atomic_load(&l->running)) {
        atomic_store(&l->cancel, true);
        return true;
    }
    if (l->joinable) {
        pthread_join(l->worker, NULL);
        l->joinable = false;
    }
    atomic_store(&l->cancel, false);
    obs_data_t *s = obs_source_get_settings(l->owner);
    const char *local = obs_data_get_string(s, "local_ip"), *peer = obs_data_get_string(s, "peer_ip");
    const char *key = obs_data_get_string(s, "secret");
    if (!private_ip(local) || !private_ip(peer) || !strcmp(local, peer)) {
        state(l, "填写两个不同的内网 IPv4 地址");
    } else if (strlen(key) < 16 || strlen(key) > 64 ||
               strspn(key, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") !=
                   strlen(key)) {
        state(l, "请使用双方一致的 16–64 位字母、数字、_ 或 -");
    } else {
        strcpy(l->local, local);
        strcpy(l->peer, peer);
        strcpy(l->secret, key);
        snprintf(l->scene_id, sizeof l->scene_id, "%s", obs_data_get_string(s, "scene"));
        snprintf(l->mic_id, sizeof l->mic_id, "%s", obs_data_get_string(s, "mic"));
        clear_secret(l, s);
        atomic_store(&l->running, true);
        state(l, "正在连接");
        if (!pthread_create(&l->worker, NULL, session, l))
            l->joinable = true;
        else {
            memset(l->secret, 0, sizeof l->secret);
            atomic_store(&l->running, false);
            state(l, "无法创建连线线程");
        }
    }
    obs_data_release(s);
    return true;
}

static bool list_scenes(void *p, obs_source_t *src)
{
    if (obs_scene_from_source(src))
        obs_property_list_add_string(p, obs_source_get_name(src), obs_source_get_uuid(src));
    return true;
}
static bool list_mics(void *p, obs_source_t *src)
{
    if (microphone(src))
        obs_property_list_add_string(p, obs_source_get_name(src), obs_source_get_uuid(src));
    return true;
}

static obs_properties_t *properties(void *data)
{
    struct link *l = data;
    bool run = l && atomic_load(&l->running);
    bool stopping = run && atomic_load(&l->cancel);
    obs_properties_t *props = obs_properties_create();
    obs_property_t *p = obs_properties_add_list(props, "scene", "发送场景", OBS_COMBO_TYPE_LIST,
                                                OBS_COMBO_FORMAT_STRING);
    obs_property_list_add_string(p, "选择独立场景", "");
    obs_enum_scenes(list_scenes, p);
    obs_property_set_enabled(p, !run);
    p = obs_properties_add_list(props, "mic", "麦克风", OBS_COMBO_TYPE_LIST, OBS_COMBO_FORMAT_STRING);
    obs_property_list_add_string(p, "选择麦克风输入", "");
    obs_enum_sources(list_mics, p);
    obs_property_set_enabled(p, !run);
    obs_property_set_enabled(obs_properties_add_text(props, "local_ip", "本机 IP", OBS_TEXT_DEFAULT),
                             !run);
    obs_property_set_enabled(obs_properties_add_text(props, "peer_ip", "对方 IP", OBS_TEXT_DEFAULT),
                             !run);
    obs_property_set_visible(
        obs_properties_add_text(props, "secret", "本次连线密钥", OBS_TEXT_PASSWORD), !run);
    const char *msg = "未连接";
    if (l) {
        pthread_mutex_lock(&l->lock);
        msg = l->state;
        pthread_mutex_unlock(&l->lock);
    }
    obs_properties_add_text(props, "status", stopping ? "正在断开" : msg, OBS_TEXT_INFO);
    p = obs_properties_add_button(props, "toggle", run ? "断开" : "连接", toggle);
    obs_property_set_enabled(p, !stopping);
    return props;
}

static struct obs_source_info link_info = {
    .id = LINK_ID,
    .type = OBS_SOURCE_TYPE_INPUT,
    .output_flags =
        OBS_SOURCE_VIDEO | OBS_SOURCE_AUDIO | OBS_SOURCE_CUSTOM_DRAW | OBS_SOURCE_DO_NOT_DUPLICATE,
    .get_name = name,
    .create = create,
    .destroy = destroy,
    .get_width = width,
    .get_height = height,
    .get_properties = properties,
    .video_render = render,
    .save = clear_secret,
    .load = clear_secret,
    .icon_type = OBS_ICON_TYPE_CAMERA,
};

bool obs_module_load(void)
{
    obs_register_source(&feed_info);
    obs_register_source(&link_info);
    return true;
}
