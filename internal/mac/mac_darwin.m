#import <Cocoa/Cocoa.h>
#import <IOKit/pwr_mgt/IOPMLib.h>
#include <libproc.h>
#include <sys/sysctl.h>

#include "_cgo_export.h"
#include "mac_darwin.h"
#include "ui_darwin.h"

static bool loopRunning;

// wgOnMain runs the block on the main thread while the run loop of serve is active (AppKit objects such as NSScreen are only kept up to
// date there), otherwise directly: the other commands are short-lived and have no run loop.
void wgOnMain(void (^block)(void)) {
	if (loopRunning && ![NSThread isMainThread]) {
		dispatch_sync(dispatch_get_main_queue(), block);
	} else {
		block();
	}
}

void wg_run_loop(void) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory]; // no Dock icon, never active by itself
		// Without this, App Nap slows down the timers of a process that has no windows
		id activity = [[NSProcessInfo processInfo] beginActivityWithOptions:NSActivityUserInitiatedAllowingIdleSystemSleep
		                                                             reason:@"managing Chrome windows"];
		[[[NSWorkspace sharedWorkspace] notificationCenter]
		    addObserverForName:NSWorkspaceDidActivateApplicationNotification
		                object:nil
		                 queue:nil
		            usingBlock:^(NSNotification *n) {
			            NSRunningApplication *a = n.userInfo[NSWorkspaceApplicationKey];
			            wgActivated(a.processIdentifier);
		            }];
		loopRunning = true;
		dispatch_async(dispatch_get_main_queue(), ^{
			wgLoopStarted();
		});
		[NSApp run];
		loopRunning = false;
		[[NSProcessInfo processInfo] endActivity:activity];
	}
}

bool wgLoopRunning(void) {
	return loopRunning;
}

void wg_stop_loop(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (wgInNestedLoop()) { // stop would only end the loop of the dialog or the menu
			wgEndNestedLoop();
			dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 50 * NSEC_PER_MSEC), dispatch_get_main_queue(), ^{
				wg_stop_loop();
			});
		} else {
			[NSApp stop:nil];
		}
		// Both take effect only after the next event
		[NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined
		                                     location:NSZeroPoint
		                                modifierFlags:0
		                                    timestamp:0
		                                 windowNumber:0
		                                      context:nil
		                                      subtype:0
		                                        data1:0
		                                        data2:0]
		         atStart:YES];
	});
}

int wg_displays(wg_display *out, int max) {
	__block int count = 0;
	wgOnMain(^{
		@autoreleasepool {
			CGDirectDisplayID ids[32];
			uint32_t n = 0;
			if (CGGetActiveDisplayList(32, ids, &n) != kCGErrorSuccess) {
				return;
			}
			double primaryH = CGDisplayBounds(CGMainDisplayID()).size.height;
			for (uint32_t i = 0; i < n && count < max; i++) {
				wg_display *d = &out[count];
				memset(d, 0, sizeof *d);
				CGRect b = CGDisplayBounds(ids[i]);
				d->id = ids[i];
				d->vendor = CGDisplayVendorNumber(ids[i]);
				d->x = b.origin.x, d->y = b.origin.y, d->w = b.size.width, d->h = b.size.height;
				d->wx = d->x, d->wy = d->y, d->ww = d->w, d->wh = d->h;
				d->scale = 1;
				d->builtin = CGDisplayIsBuiltin(ids[i]);
				d->primary = CGDisplayIsMain(ids[i]);
				CGSize mm = CGDisplayScreenSize(ids[i]);
				d->mmw = lround(mm.width), d->mmh = lround(mm.height);
				CGDisplayModeRef mode = CGDisplayCopyDisplayMode(ids[i]);
				if (mode) {
					d->hz = CGDisplayModeGetRefreshRate(mode);
					CFArrayRef all = CGDisplayCopyAllDisplayModes(ids[i], NULL);
					for (CFIndex k = 0; all && k < CFArrayGetCount(all); k++) {
						CGDisplayModeRef m = (CGDisplayModeRef)CFArrayGetValueAtIndex(all, k);
						if (CGDisplayModeGetWidth(m) == CGDisplayModeGetWidth(mode) && CGDisplayModeGetHeight(m) == CGDisplayModeGetHeight(mode)) {
							d->maxHz = MAX(d->maxHz, CGDisplayModeGetRefreshRate(m));
						}
					}
					if (all) {
						CFRelease(all);
					}
					CGDisplayModeRelease(mode);
				}
				CFUUIDRef uuid = CGDisplayCreateUUIDFromDisplayID(ids[i]);
				if (uuid) {
					CFStringRef s = CFUUIDCreateString(NULL, uuid);
					CFStringGetCString(s, d->uuid, sizeof d->uuid, kCFStringEncodingUTF8);
					CFRelease(s);
					CFRelease(uuid);
				}
				for (NSScreen *s in [NSScreen screens]) {
					if ([s.deviceDescription[@"NSScreenNumber"] unsignedIntValue] != ids[i]) {
						continue;
					}
					NSRect v = s.visibleFrame; // origin at the bottom left of the primary display
					d->wx = v.origin.x, d->wy = primaryH - v.origin.y - v.size.height, d->ww = v.size.width, d->wh = v.size.height;
					d->scale = s.backingScaleFactor;
					if (d->hz == 0) {
						d->hz = s.maximumFramesPerSecond; // built-in panels report no rate in their mode
					}
					strlcpy(d->name, s.localizedName.UTF8String ?: "", sizeof d->name);
				}
				d->maxHz = MAX(d->maxHz, d->hz);
				count++;
			}
		}
	});
	return count;
}

int wg_windows(wg_window **out) {
	*out = NULL;
	CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
	if (!list) {
		return 0;
	}
	int count = 0;
	@autoreleasepool {
		NSArray *ws = (__bridge NSArray *)list;
		*out = calloc(ws.count + 1, sizeof **out);
		for (NSDictionary *w in ws) {
			wg_window *o = &(*out)[count++];
			CGRect r = CGRectZero;
			CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)w[(id)kCGWindowBounds], &r);
			o->number = [w[(id)kCGWindowNumber] unsignedIntValue];
			o->pid = [w[(id)kCGWindowOwnerPID] intValue];
			o->layer = [w[(id)kCGWindowLayer] intValue];
			o->alpha = [w[(id)kCGWindowAlpha] doubleValue];
			o->x = r.origin.x, o->y = r.origin.y, o->w = r.size.width, o->h = r.size.height;
			strlcpy(o->owner, [w[(id)kCGWindowOwnerName] UTF8String] ?: "", sizeof o->owner);
		}
	}
	CFRelease(list);
	return count;
}

static void fillProc(wg_proc *p, const struct kinfo_proc *k) {
	p->pid = k->kp_proc.p_pid;
	p->ppid = k->kp_eproc.e_ppid;
	p->created = (int64_t)k->kp_proc.p_starttime.tv_sec * 1000000 + k->kp_proc.p_starttime.tv_usec;
	p->zombie = k->kp_proc.p_stat == SZOMB;
	strlcpy(p->comm, k->kp_proc.p_comm, sizeof p->comm);
}

int wg_procs(wg_proc **out) {
	*out = NULL;
	int mib[] = {CTL_KERN, KERN_PROC, KERN_PROC_ALL};
	for (int try = 0; try < 5; try++) { // the list may grow between the two calls
		size_t size = 0;
		if (sysctl(mib, 3, NULL, &size, NULL, 0) != 0) {
			return -1;
		}
		size += 64 * sizeof(struct kinfo_proc);
		struct kinfo_proc *ks = malloc(size);
		if (sysctl(mib, 3, ks, &size, NULL, 0) != 0) {
			free(ks);
			continue;
		}
		int n = size / sizeof *ks;
		*out = calloc(n + 1, sizeof **out);
		for (int i = 0; i < n; i++) {
			fillProc(&(*out)[i], &ks[i]);
		}
		free(ks);
		return n;
	}
	return -1;
}

bool wg_proc_info(int pid, wg_proc *out) {
	int mib[] = {CTL_KERN, KERN_PROC, KERN_PROC_PID, pid};
	struct kinfo_proc k;
	size_t size = sizeof k;
	if (sysctl(mib, 4, &k, &size, NULL, 0) != 0 || size == 0) {
		return false;
	}
	fillProc(out, &k);
	return true;
}

int wg_proc_args(int pid, char **out) {
	*out = NULL;
	int mib[] = {CTL_KERN, KERN_PROCARGS2, pid};
	size_t size = 0;
	if (sysctl(mib, 3, NULL, &size, NULL, 0) != 0 || size == 0) {
		return 0;
	}
	*out = malloc(size);
	if (sysctl(mib, 3, *out, &size, NULL, 0) != 0) {
		free(*out);
		*out = NULL;
		return 0;
	}
	return size;
}

int wg_front(void) {
	__block int pid = 0;
	wgOnMain(^{
		@autoreleasepool {
			pid = [NSWorkspace sharedWorkspace].frontmostApplication.processIdentifier;
		}
	});
	return pid;
}

bool wg_activate(int pid) {
	__block bool ok = false;
	wgOnMain(^{
		@autoreleasepool {
			ok = [[NSRunningApplication runningApplicationWithProcessIdentifier:pid] activateWithOptions:0];
		}
	});
	return ok;
}

void wg_read_input(wg_input *out) {
	// The combined state includes screen sharing, whose events are not hardware events. Commands of CDP are in neither state
	const CGEventSourceStateID src = kCGEventSourceStateCombinedSessionState;
	out->downAgo = CGEventSourceSecondsSinceLastEventType(src, kCGEventLeftMouseDown);
	out->upAgo = CGEventSourceSecondsSinceLastEventType(src, kCGEventLeftMouseUp);
	out->cmd = (CGEventSourceFlagsState(src) & kCGEventFlagMaskCommand) != 0;
	out->tab = CGEventSourceKeyState(src, 48); // kVK_Tab
	CGEventRef e = CGEventCreate(NULL);
	if (e) {
		CGPoint p = CGEventGetLocation(e);
		out->x = p.x, out->y = p.y;
		CFRelease(e);
	}
}

int wg_session(bool *locked, bool *screenOff) {
	CFDictionaryRef d = CGSessionCopyCurrentDictionary();
	if (!d) {
		return -1; // no desktop session
	}
	@autoreleasepool {
		*locked = [((__bridge NSDictionary *)d)[@"CGSSessionScreenIsLocked"] boolValue];
	}
	CFRelease(d);
	*screenOff = CGDisplayIsAsleep(CGMainDisplayID());
	return 0;
}

int wg_keep_display_on(bool on) {
	static IOPMAssertionID held;
	if (on && !held) {
		return IOPMAssertionCreateWithName(kIOPMAssertionTypePreventUserIdleDisplaySleep, kIOPMAssertionLevelOn, CFSTR("wingrid"), &held);
	}
	if (!on && held) {
		IOPMAssertionRelease(held);
		held = 0;
	}
	return 0;
}

bool wg_language(char *out, int max) {
	@autoreleasepool {
		NSString *l = [NSLocale preferredLanguages].firstObject;
		return l && strlcpy(out, l.UTF8String, max) > 0;
	}
}
