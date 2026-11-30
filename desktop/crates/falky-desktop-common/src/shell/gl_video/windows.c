#define WIN32_LEAN_AND_MEAN
#include <windows.h>

static LRESULT CALLBACK canvas_proc(HWND window, UINT msg, WPARAM w, LPARAM l) {
    if (msg == WM_NCHITTEST) return HTTRANSPARENT;
    if (msg == WM_ERASEBKGND) return 1;
    return DefWindowProcW(window, msg, w, l);
}

HWND falky_win32_canvas(HWND parent) {
    HINSTANCE instance = GetModuleHandleW(NULL);
    WNDCLASSW cls = {0};
    cls.style = CS_OWNDC;
    cls.lpfnWndProc = canvas_proc;
    cls.hInstance = instance;
    cls.lpszClassName = L"FalkyOpenGLShare";
    if (!RegisterClassW(&cls) && GetLastError() != ERROR_CLASS_ALREADY_EXISTS) return NULL;
    HWND child = CreateWindowExW(WS_EX_NOACTIVATE, cls.lpszClassName, L"",
                           WS_CHILD | WS_DISABLED | WS_CLIPSIBLINGS, 0, 0, 1, 1,
                           parent, NULL, instance, NULL);
    LONG_PTR style = GetWindowLongPtrW(parent, GWL_STYLE);
    if (child && !(style & WS_CLIPCHILDREN)) {
        SetWindowLongPtrW(parent, GWL_STYLE, style | WS_CLIPCHILDREN);
        SetWindowLongPtrW(child, GWLP_USERDATA, 1);
    }
    return child;
}

void falky_canvas_place(HWND window, int x, int y, int width, int height, int scale) {
    (void)scale;
    SetWindowPos(window, HWND_TOP, x, y, width, height, SWP_NOACTIVATE | SWP_SHOWWINDOW);
}
void falky_canvas_drop(HWND window) {
    HWND parent = GetParent(window);
    if (parent && GetWindowLongPtrW(window, GWLP_USERDATA))
        SetWindowLongPtrW(parent, GWL_STYLE, GetWindowLongPtrW(parent, GWL_STYLE) & ~WS_CLIPCHILDREN);
    DestroyWindow(window);
}
