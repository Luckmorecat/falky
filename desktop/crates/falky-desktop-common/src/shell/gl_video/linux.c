#include <X11/Xlib.h>
#include <X11/extensions/shape.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <wayland-client.h>

struct Canvas {
    Display *xdisplay;
    Window xwindow;
    struct wl_display *display;
    struct wl_event_queue *queue;
    struct wl_compositor *compositor;
    struct wl_subcompositor *subcompositor;
    struct wl_subsurface *subsurface;
    struct wl_surface *surface;
};

void falky_canvas_drop(struct Canvas *canvas) {
    if (canvas->xdisplay) XCloseDisplay(canvas->xdisplay);
    if (canvas->subsurface) wl_subsurface_destroy(canvas->subsurface);
    if (canvas->surface) wl_surface_destroy(canvas->surface);
    if (canvas->subcompositor) wl_subcompositor_destroy(canvas->subcompositor);
    if (canvas->compositor) wl_compositor_destroy(canvas->compositor);
    if (canvas->queue) wl_event_queue_destroy(canvas->queue);
    free(canvas);
}

static void global(void *data, struct wl_registry *registry, uint32_t name,
                   const char *interface, uint32_t version) {
    struct Canvas *canvas = data;
    if (!canvas->compositor && strcmp(interface, wl_compositor_interface.name) == 0 && version >= 3)
        canvas->compositor = wl_registry_bind(registry, name, &wl_compositor_interface, 3);
    if (!canvas->subcompositor && strcmp(interface, wl_subcompositor_interface.name) == 0)
        canvas->subcompositor = wl_registry_bind(registry, name, &wl_subcompositor_interface, 1);
}
static void removed(void *data, struct wl_registry *registry, uint32_t name) {
    (void)data; (void)registry; (void)name;
}
static const struct wl_registry_listener globals = {global, removed};

struct Canvas *falky_wayland_canvas(struct wl_display *display, struct wl_surface *parent,
                                   struct wl_surface **child) {
    struct Canvas *canvas = calloc(1, sizeof(*canvas));
    if (!canvas) return NULL;
    canvas->display = display;
    canvas->queue = wl_display_create_queue(display);
    if (!canvas->queue) goto failed;
    struct wl_display *wrapper = wl_proxy_create_wrapper(display);
    if (!wrapper) goto failed;
    wl_proxy_set_queue((struct wl_proxy *)wrapper, canvas->queue);
    struct wl_registry *registry = wl_display_get_registry(wrapper);
    wl_proxy_wrapper_destroy(wrapper);
    if (!registry) goto failed;
    wl_registry_add_listener(registry, &globals, canvas);
    int result = wl_display_roundtrip_queue(display, canvas->queue);
    wl_registry_destroy(registry);
    if (result < 0 || !canvas->compositor || !canvas->subcompositor) goto failed;

    canvas->surface = wl_compositor_create_surface(canvas->compositor);
    if (!canvas->surface) goto failed;
    canvas->subsurface = wl_subcompositor_get_subsurface(canvas->subcompositor, canvas->surface, parent);
    if (!canvas->subsurface) goto failed;
    struct wl_region *empty = wl_compositor_create_region(canvas->compositor);
    if (!empty) goto failed;
    wl_surface_set_input_region(canvas->surface, empty);
    wl_region_destroy(empty);
    wl_subsurface_set_desync(canvas->subsurface);
    *child = canvas->surface;
    return canvas;
failed:
    falky_canvas_drop(canvas);
    return NULL;
}

struct Canvas *falky_x11_canvas(Display *display, unsigned long parent, unsigned long *child,
                               unsigned long *visual, Display **connection) {
    XWindowAttributes attributes;
    if (!XGetWindowAttributes(display, parent, &attributes)) return NULL;
    struct Canvas *canvas = calloc(1, sizeof(*canvas));
    if (!canvas) return NULL;
    canvas->xdisplay = XOpenDisplay(DisplayString(display));
    if (!canvas->xdisplay) { free(canvas); return NULL; }
    canvas->xwindow = XCreateSimpleWindow(canvas->xdisplay, parent, 0, 0, 1, 1, 0, 0, 0);
    if (!canvas->xwindow) { falky_canvas_drop(canvas); return NULL; }
    int major, minor;
    if (!XShapeQueryVersion(canvas->xdisplay, &major, &minor) || (major == 1 && minor < 1)) {
        falky_canvas_drop(canvas);
        return NULL;
    }
    // Let XInput2 route clicks on the picture to the parent’s fullscreen control.
    XShapeCombineRectangles(canvas->xdisplay, canvas->xwindow, ShapeInput, 0, 0, NULL, 0, ShapeSet, Unsorted);
    *connection = canvas->xdisplay;
    *child = canvas->xwindow;
    *visual = XVisualIDFromVisual(attributes.visual);
    return canvas;
}

void falky_canvas_place(struct Canvas *canvas, int x, int y, int width, int height, int scale) {
    if (canvas->xdisplay) {
        XMoveResizeWindow(canvas->xdisplay, canvas->xwindow, x, y, width, height);
        XMapWindow(canvas->xdisplay, canvas->xwindow);
        XFlush(canvas->xdisplay);
    } else {
        wl_display_dispatch_queue_pending(canvas->display, canvas->queue);
        wl_subsurface_set_position(canvas->subsurface, x, y);
        wl_surface_set_buffer_scale(canvas->surface, scale);
    }
}
