#pragma once

#include <stdbool.h>

#define WG_PANEL_RADIUS 12

enum { WG_FILL, WG_STROKE, WG_CIRCLE, WG_TEXT, WG_ICON };

// wg_op is one drawing operation (points, origin at the top left).
typedef struct {
	int kind;
	double x, y, w, h, radius, width;
	double r, g, b, a;
	const char *text;
	double fontSize;
	int fontWeight;
	int align; // 0 left, 1 center, 2 right
} wg_op;

// onMain runs a block on the main thread and waits for it (mac_darwin.m).
void wgOnMain(void (^block)(void));
bool wgLoopRunning(void);
// Whether a dialog or the menu runs its own event loop right now, which would swallow a request to stop the main one.
bool wgInNestedLoop(void);
void wgEndNestedLoop(void);

void wg_ui_open(const void *ico, int icoLen, const char *name);
void wg_ui_close(void);
int wg_text_width(double size, int weight, const char *s);
bool wg_dark(void);
void wg_panel_open(bool pinned);
void wg_panel_hide(void);
void wg_panel_content(const wg_op *ops, int n, int w, int h);
void wg_notice_show(const wg_op *ops, int n, int w, int h);
void wg_menu_add(int depth, int id, const char *label, bool checked, bool enabled); // label "" is a separator
void wg_menu_open(void);
void wg_menu_end(void);
bool wg_confirm(const char *title, const char *text, const char *details, const char *ok, const char *cancel);
