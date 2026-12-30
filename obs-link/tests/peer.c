// Linux integration peer. Each participant gets a separate private profile.
#include <X11/Xlib.h>
#include <assert.h>
#include <obs.h>
#include <obs-nix-platform.h>
#include <graphics/vec4.h>
#include <util/platform.h>
#include <stdatomic.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int side;
static atomic_int received, packets, loud, silent, wrong;
static atomic_bool measure_silence;
static atomic_uint_fast64_t last_tone;
static const char *label(void *p)
{
    (void)p;
    return "Synthetic input";
}
static void *init(obs_data_t *s, obs_source_t *src)
{
    (void)s;
    return src;
}
static void noop(void *p) { (void)p; }
static uint32_t w(void *p)
{
    (void)p;
    return 640;
}
static uint32_t h(void *p)
{
    (void)p;
    return 360;
}

static void draw(void *p, gs_effect_t *unused)
{
    (void)p;
    (void)unused;
    gs_effect_t *e = obs_get_base_effect(OBS_EFFECT_SOLID);
    gs_effect_set_color(gs_effect_get_param_by_name(e, "color"), side ? 0xffff0000 : 0xff0000ff);
    while (gs_effect_loop(e, "Solid"))
        gs_draw_sprite(NULL, 0, 640, 360);
}

static struct obs_source_info color_info = {.id = "duo_test_color",
                                            .type = OBS_SOURCE_TYPE_INPUT,
                                            .output_flags =
                                                OBS_SOURCE_VIDEO | OBS_SOURCE_CUSTOM_DRAW,
                                            .get_name = label,
                                            .create = init,
                                            .destroy = noop,
                                            .get_width = w,
                                            .get_height = h,
                                            .video_render = draw};
static struct obs_source_info mic_info = {.id = "pulse_input_capture",
                                          .type = OBS_SOURCE_TYPE_INPUT,
                                          .output_flags = OBS_SOURCE_AUDIO,
                                          .get_name = label,
                                          .create = init,
                                          .destroy = noop};

static void recv_frame(void *p, struct video_data *v)
{
    (void)p;
    const uint8_t *bg = v->data[0] + 10 * v->linesize[0] + 40;
    const uint8_t *a = v->data[0] + 180 * v->linesize[0] + 320 * 4;
    if (bg[side ? 2 : 0] > 180 && a[side ? 0 : 2] > 180 && a[1] < 70)
        ++received;
}

static void recv_audio(void *ctx, obs_source_t *s, const struct audio_data *in, bool muted)
{
    (void)ctx;
    (void)s;
    (void)muted;
    const float *x = (const float *)in->data[0];
    double max = 0, expect = 0, other = 0, es = 0, os = 0;
    for (unsigned i = 0; i < in->frames; ++i) {
        double arg = 2 * M_PI * i / 48000;
        if (fabs(x[i]) > max)
            max = fabs(x[i]);
        expect += x[i] * cos(arg * (side ? 440 : 880));
        es += x[i] * sin(arg * (side ? 440 : 880));
        other += x[i] * cos(arg * (side ? 880 : 440));
        os += x[i] * sin(arg * (side ? 880 : 440));
    }
    ++packets;
    if (atomic_load(&measure_silence)) {
        if (max < 0.001)
            ++silent;
    } else if (max > .03) {
        if (hypot(expect, es) > 3 * hypot(other, os)) {
            ++loud;
            atomic_store(&last_tone, os_gettime_ns());
        }
        if (hypot(other, os) > 3 * hypot(expect, es))
            ++wrong;
    }
}

static void module(const char *file, const char *dir)
{
    obs_module_t *m = NULL;
    assert(obs_open_module(&m, file, dir) == MODULE_SUCCESS && obs_init_module(m));
}

static void press(obs_source_t *src, const char *button)
{
    obs_properties_t *p = obs_source_properties(src);
    assert(p);
    obs_property_t *b = obs_properties_get(p, button);
    assert(b);
    obs_property_button_clicked(b, src);
    obs_properties_destroy(p);
}

static void status(obs_source_t *src)
{
    obs_properties_t *p = obs_source_properties(src);
    printf("STATUS %d %s video=%d audio=%d tones=%d wrong=%d silent=%d\n", side,
           obs_property_description(obs_properties_get(p, "status")), received, packets, loud,
           wrong, silent);
    fflush(stdout);
    obs_properties_destroy(p);
}

int main(int argc, char **argv)
{
    assert(argc == 4);
    const char *scenario = argv[3];
    side = atoi(argv[1]);
    XInitThreads();
    Display *d = XOpenDisplay(NULL);
    assert(d);
    obs_set_nix_platform(OBS_NIX_PLATFORM_X11_EGL);
    obs_set_nix_platform_display(d);
    assert(obs_startup("en-US", getenv("XDG_CONFIG_HOME"), NULL));
    obs_add_data_path(getenv("OBS_DATA"));
    struct obs_audio_info ai = {.samples_per_sec = 48000, .speakers = SPEAKERS_STEREO};
    assert(obs_reset_audio(&ai));
    struct obs_video_info vi = {.graphics_module = "libobs-opengl.so.1",
                                .base_width = 640,
                                .base_height = 360,
                                .output_width = 640,
                                .output_height = 360,
                                .fps_num = 30,
                                .fps_den = 1,
                                .output_format = VIDEO_FORMAT_BGRA,
                                .colorspace = VIDEO_CS_709,
                                .range = VIDEO_RANGE_FULL};
    assert(obs_reset_video(&vi) == OBS_VIDEO_SUCCESS);
    const char *mods[] = {"obs-x264", "obs-ffmpeg", "rtmp-services"};
    for (unsigned i = 0; i < 3; i++) {
        char so[1024], dir[1024];
        snprintf(so, sizeof so, "%s/%s.so", getenv("OBS_MODULES"), mods[i]);
        snprintf(dir, sizeof dir, "%s/%s", getenv("OBS_RESOURCES"), mods[i]);
        module(so, dir);
    }
    module(argv[2], ".");
    obs_register_source(&color_info);
    obs_register_source(&mic_info);
    obs_source_t *color = obs_source_create(color_info.id, "Local video", NULL, NULL);
    obs_source_t *mic = obs_source_create(mic_info.id, "Test mic", NULL, NULL);
    obs_source_t *other = obs_source_create(mic_info.id, "Unselected mic", NULL, NULL);
    obs_scene_t *clean = obs_scene_create("Clean");
    obs_scene_t *program = obs_scene_create("Program");
    assert(obs_scene_add(clean, color) && obs_scene_add(program, color));
    bool room = !strncmp(scenario, "room-", 5);
    obs_source_t *link = obs_source_create("obs_link_room", "Return", NULL, NULL);
    assert(link);
    obs_sceneitem_t *tile = obs_scene_add(program, link);
    assert(tile);
    struct vec2 pos = {.x = 80, .y = 45}, scale = {.x = .5f, .y = .5f};
    obs_sceneitem_set_pos(tile, &pos);
    obs_sceneitem_set_scale(tile, &scale);
    obs_set_output_source(0, obs_scene_get_source(program));
    obs_set_output_source(1, mic);
    obs_set_output_source(2, other);
    obs_add_raw_video_callback(NULL, recv_frame, NULL);
    obs_source_add_audio_capture_callback(link, recv_audio, NULL);
    obs_data_t *s = obs_source_get_settings(link);
    bool reject = !strcmp(scenario, "reject");
    bool unbound = !strcmp(scenario, "unbound");
    bool test_reload = !strcmp(scenario, "reload");
    obs_data_set_string(s, "scene",
                        obs_source_get_uuid(obs_scene_get_source(reject ? program : clean)));
    obs_data_set_string(s, "mic", obs_source_get_uuid(mic));
    if (side) {
        FILE *f = fopen(getenv("LINK_CODE_FILE"), "r");
        char code[64];
        assert(f && fgets(code, sizeof code, f));
        fclose(f);
        obs_data_set_string(s, "room_number", code);
    }
    obs_properties_t *options = obs_source_properties(link);
    assert(!obs_properties_get(options, "peer_ip") && !obs_properties_get(options, "local_ip"));
    assert(obs_property_list_item_count(obs_properties_get(options, "scene")) >= 3);
    assert(obs_property_list_item_count(obs_properties_get(options, "mic")) >= 3);
    obs_properties_destroy(options);
    if (!strcmp(scenario, "room-direct") && !side) {
        FILE *f = fopen(getenv("LINK_BIND_FILE"), "r");
        char setup[128];
        assert(f && fgets(setup, sizeof setup, f));
        fclose(f);
        obs_data_set_string(s, "host_setup", setup);
        press(link, "bind_server");
        assert(!obs_data_has_user_value(s, "host_setup"));
        bool bound = false;
        for (int i = 0; i < 80 && !bound; i++) {
            os_sleep_ms(50);
            options = obs_source_properties(link);
            bound = obs_properties_get(options, "create_room") &&
                    strstr(obs_property_description(obs_properties_get(options, "status")),
                           "服务器已绑定");
            obs_properties_destroy(options);
        }
        if (!bound)
            status(link);
        assert(bound && !received && !packets);
    }
    press(link, side ? "join_room" : "create_room");
    if (room) {
        assert(!obs_data_has_user_value(s, "room_number"));
        if (!side) {
            bool created = false;
            for (int i = 0; i < 100 && !created; i++) {
                os_sleep_ms(50);
                options = obs_source_properties(link);
                obs_property_t *prop = obs_properties_get(options, "room_code");
                if (prop) {
                    const char *code = strpbrk(obs_property_description(prop),
                                               "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ");
                    assert(code && strlen(code) == 44);
                    FILE *f = fopen(getenv("LINK_CODE_FILE"), "w");
                    assert(f && fputs(code, f) >= 0);
                    fclose(f);
                    created = true;
                }
                obs_properties_destroy(options);
            }
            if (!created)
                status(link);
            assert(created);
        }
    }
    assert(!obs_data_has_user_value(s, "host_setup"));
    obs_data_release(s);
    uint64_t start = os_gettime_ns(), muted_at = 0;
    int rounds = room ? 400 : 35;
    for (int i = 0; i < rounds; i++) {
        if (i % 50 == 0)
            status(link);
        if (i == 260) {
            muted_at = os_gettime_ns();
            obs_source_set_muted(mic, true);
        }
        if (i == 335)
            atomic_store(&measure_silence, true);
        float tone[960];
        for (int j = 0; j < 960; j++)
            tone[j] = .25 * sin(2 * M_PI * (i * 960 + j) * (side ? 880 : 440) / 48000);
        struct obs_source_audio a = {.data = {(uint8_t *)tone, (uint8_t *)tone},
                                     .frames = 960,
                                     .speakers = SPEAKERS_STEREO,
                                     .format = AUDIO_FORMAT_FLOAT_PLANAR,
                                     .samples_per_sec = 48000,
                                     .timestamp = start + i * 20000000ULL};
        obs_source_output_audio(mic, &a);
        for (int j = 0; j < 960; j++)
            tone[j] = .45 * sin(2 * M_PI * (i * 960 + j) * 1700 / 48000);
        obs_source_output_audio(other, &a);
        os_sleepto_ns(start + (i + 1) * 20000000ULL);
    }
    status(link);
    if (test_reload) {
        assert(obs_scene_add(clean, link));
        os_sleep_ms(650);
    }
    if (room) {
        // Only the host presses disconnect. The guest must automatically reset.
        if (!side)
            press(link, "toggle");
    }
    os_sleep_ms(550);
    status(link);
    options = obs_source_properties(link);
    if (room)
        assert(obs_properties_get(options, "create_room"));
    if (unbound)
        assert(
            strstr(obs_property_description(obs_properties_get(options, "status")), "绑定服务器"));
    if (reject || test_reload) {
        assert(strstr(obs_property_description(obs_properties_get(options, "status")), "连线来源"));
        assert(!received && !packets);
    }
    obs_properties_destroy(options);
    obs_source_remove_audio_capture_callback(link, recv_audio, NULL);
    obs_remove_raw_video_callback(recv_frame, NULL);
    obs_set_output_source(0, NULL);
    obs_set_output_source(1, NULL);
    obs_set_output_source(2, NULL);
    obs_scene_release(program);
    obs_scene_release(clean);
    obs_source_release(color);
    obs_source_release(mic);
    obs_source_release(other);
    obs_source_release(link);
    obs_wait_for_destroy_queue();
    obs_shutdown();
    XCloseDisplay(d);
    if (muted_at)
        printf("TIMES mute=%llu last_signal=%llu\n", (unsigned long long)muted_at,
               (unsigned long long)last_tone);
    printf("RESULT side=%d video=%d audio=%d tones=%d wrong=%d muted=%d\n", side, received, packets,
           loud, wrong, silent);
    if (!room)
        return received || packets;
    return received < 25 || loud < 15 || wrong > 3 || silent < 8;
}
