#pragma once

#include <stdbool.h>
#include <stdint.h>

typedef struct {
	uint32_t id, vendor;
	int x, y, w, h;     // bounds in points, origin at the top left of the primary display
	int wx, wy, ww, wh; // work area without the menu bar and the Dock
	int mmw, mmh;
	double scale, hz, maxHz;
	bool builtin, primary;
	char uuid[40], name[128];
} wg_display;

typedef struct {
	uint32_t number;
	int pid, layer;
	int x, y, w, h;
	double alpha;
	char owner[128];
} wg_window;

typedef struct {
	int pid, ppid;
	int64_t created; // microseconds since 1970
	bool zombie;
	char comm[20];
} wg_proc;

typedef struct {
	double downAgo, upAgo; // seconds since the last press / release of the left mouse button
	double x, y;           // position of the pointer
	bool cmd, tab;         // whether these keys are down
} wg_input;

void wg_run_loop(void);
void wg_stop_loop(void);
int wg_displays(wg_display *out, int max);
int wg_windows(wg_window **out);
int wg_procs(wg_proc **out);
bool wg_proc_info(int pid, wg_proc *out);
int wg_proc_args(int pid, char **out);
int wg_front(void);
bool wg_activate(int pid);
void wg_read_input(wg_input *out);
int wg_session(bool *locked, bool *screenOff);
int wg_keep_display_on(bool on);
bool wg_language(char *out, int max);
