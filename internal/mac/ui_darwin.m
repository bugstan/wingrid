#import <Cocoa/Cocoa.h>

#include "_cgo_export.h"
#include "ui_darwin.h"

// Menu bar icon, hover panel, notices and the confirmation dialog. Everything here runs on the main thread. The panels never become active
// or key, so showing them does not take the focus.

static const double hoverDelay = 0.4; // how long the pointer must rest on the icon; crossing the menu bar must not open the panel
static const double hideDelay = 0.3;  // leaves time to move from the icon to the panel
static const double noticeTime = 8;

static NSStatusItem *item;
static NSImage *appIcon;
static bool menuOpen;

static NSString *str(const char *s) {
	return [NSString stringWithUTF8String:s] ?: @"";
}

static NSFont *fontOf(double size, int weight) {
	return [NSFont systemFontOfSize:size weight:weight >= 600 ? NSFontWeightSemibold : NSFontWeightRegular];
}

// ---- panels ----

@interface WGOp : NSObject {
  @public
	wg_op op;
	NSString *text;
}
@end
@implementation WGOp
@end

@interface WGView : NSView
@property(nonatomic) NSArray<WGOp *> *ops;
@property(nonatomic) bool closesOnClick;
@end

@implementation WGView
- (BOOL)isFlipped {
	return YES;
}
- (BOOL)acceptsFirstMouse:(NSEvent *)e {
	return YES;
}
- (void)mouseDown:(NSEvent *)e {
	if (self.closesOnClick) {
		[self.window orderOut:nil];
	}
}
- (void)drawRect:(NSRect)dirty {
	for (WGOp *o in self.ops) {
		wg_op p = o->op;
		NSRect r = NSMakeRect(p.x, p.y, p.w, p.h);
		NSColor *c = [NSColor colorWithSRGBRed:p.r green:p.g blue:p.b alpha:p.a];
		[c set];
		switch (p.kind) {
		case WG_FILL:
			[[NSBezierPath bezierPathWithRoundedRect:r xRadius:p.radius yRadius:p.radius] fill];
			break;
		case WG_STROKE: {
			NSBezierPath *b = [NSBezierPath bezierPathWithRoundedRect:NSInsetRect(r, p.width / 2, p.width / 2) xRadius:p.radius yRadius:p.radius];
			b.lineWidth = p.width;
			[b stroke];
			break;
		}
		case WG_CIRCLE:
			[[NSBezierPath bezierPathWithOvalInRect:r] fill];
			break;
		case WG_TEXT: {
			NSDictionary *attr = @{NSFontAttributeName : fontOf(p.fontSize, p.fontWeight), NSForegroundColorAttributeName : c};
			NSSize s = [o->text sizeWithAttributes:attr];
			double x = p.align == 1 ? p.x + (p.w - s.width) / 2 : p.align == 2 ? p.x + p.w - s.width : p.x;
			[o->text drawAtPoint:NSMakePoint(x, p.y + (p.h - s.height) / 2) withAttributes:attr];
			break;
		}
		case WG_ICON:
			[NSGraphicsContext currentContext].imageInterpolation = NSImageInterpolationHigh;
			[appIcon drawInRect:r fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1 respectFlipped:YES hints:nil];
			break;
		}
	}
}
@end

static NSPanel *newPanel(void) {
	NSPanel *p = [[NSPanel alloc] initWithContentRect:NSMakeRect(0, 0, 10, 10)
	                                        styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
	                                          backing:NSBackingStoreBuffered
	                                            defer:YES];
	p.level = NSPopUpMenuWindowLevel;
	p.opaque = NO;
	p.backgroundColor = NSColor.clearColor;
	p.hasShadow = YES;
	p.hidesOnDeactivate = NO; // this app is never active
	p.releasedWhenClosed = NO;
	p.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenAuxiliary | NSWindowCollectionBehaviorTransient;
	NSVisualEffectView *back = [[NSVisualEffectView alloc] initWithFrame:NSMakeRect(0, 0, 10, 10)];
	back.material = NSVisualEffectMaterialPopover;
	back.state = NSVisualEffectStateActive;
	const double radius = WG_PANEL_RADIUS;
	back.maskImage = [NSImage imageWithSize:NSMakeSize(2 * radius + 1, 2 * radius + 1)
	                                flipped:NO
	                         drawingHandler:^BOOL(NSRect r) {
		                         [NSColor.blackColor set];
		                         [[NSBezierPath bezierPathWithRoundedRect:r xRadius:radius yRadius:radius] fill];
		                         return YES;
	                         }];
	back.maskImage.capInsets = NSEdgeInsetsMake(radius, radius, radius, radius);
	back.maskImage.resizingMode = NSImageResizingModeStretch;
	WGView *view = [[WGView alloc] initWithFrame:back.bounds];
	view.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	[back addSubview:view];
	p.contentView = back;
	return p;
}

static WGView *viewOf(NSPanel *p) {
	return p.contentView.subviews.firstObject;
}

static void setContent(NSPanel *p, const wg_op *ops, int n, NSRect frame) {
	NSMutableArray *a = [NSMutableArray arrayWithCapacity:n];
	for (int i = 0; i < n; i++) {
		WGOp *o = [WGOp new];
		o->op = ops[i];
		o->text = ops[i].text ? str(ops[i].text) : @"";
		o->op.text = NULL; // belongs to the caller
		[a addObject:o];
	}
	WGView *v = viewOf(p);
	v.ops = a;
	if (!NSEqualRects(p.frame, frame)) {
		[p setFrame:frame display:NO];
		[p invalidateShadow];
	}
	v.needsDisplay = YES;
}

// ---- controller ----

@interface WGController : NSObject <NSMenuDelegate>
@property(nonatomic) NSPanel *panel, *notice;
@property(nonatomic) NSTimer *hoverTimer, *watchTimer, *refreshTimer, *noticeTimer;
@property(nonatomic) NSDate *lastSeen;
@property(nonatomic) bool pinned; // stays open without the pointer (tests)
@end

static WGController *ctl;

static NSRect iconRect(void) {
	NSView *b = item.button;
	return [b.window convertRectToScreen:[b convertRect:b.bounds toView:nil]];
}

static NSTimer *timer(double seconds, bool repeats, void (^f)(NSTimer *)) {
	NSTimer *t = [NSTimer timerWithTimeInterval:seconds repeats:repeats block:f];
	[[NSRunLoop mainRunLoop] addTimer:t forMode:NSRunLoopCommonModes];
	return t;
}

@implementation WGController
- (void)mouseEntered:(NSEvent *)e {
	wgUIHover();
	[self.hoverTimer invalidate];
	self.hoverTimer = timer(hoverDelay, false, ^(NSTimer *t) {
		if (!menuOpen && !NSApp.modalWindow && NSPointInRect(NSEvent.mouseLocation, iconRect())) {
			[self open:self.panel.visible && self.pinned];
		}
	});
}

- (void)mouseExited:(NSEvent *)e {
	[self.hoverTimer invalidate];
}

- (void)open:(bool)pinned {
	self.pinned = pinned;
	self.lastSeen = [NSDate date];
	wgUIPanel(); // calls wg_panel_content
	if (self.panel.visible) {
		return;
	}
	[self.panel orderFrontRegardless];
	self.refreshTimer = timer(1, true, ^(NSTimer *t) {
		wgUIPanel();
	});
	self.watchTimer = timer(0.1, true, ^(NSTimer *t) {
		NSPoint p = NSEvent.mouseLocation;
		if (self.pinned || NSPointInRect(p, iconRect()) || NSPointInRect(p, self.panel.frame)) {
			self.lastSeen = [NSDate date];
		} else if (-self.lastSeen.timeIntervalSinceNow > hideDelay) {
			[self hide];
		}
	});
}

- (void)hide {
	self.pinned = false;
	[self.refreshTimer invalidate];
	[self.watchTimer invalidate];
	[self.panel orderOut:nil];
}

- (void)menuNeedsUpdate:(NSMenu *)menu {
	[menu removeAllItems];
	wgUIMenu(); // calls wg_menu_add
}

- (void)menuWillOpen:(NSMenu *)menu {
	menuOpen = true;
	[self.hoverTimer invalidate];
	[self hide];
}

- (void)menuDidClose:(NSMenu *)menu {
	menuOpen = false;
}

- (void)choose:(NSMenuItem *)i {
	wgUICommand(i.tag);
}
@end

// menuBarImage draws the shapes of assets/tray.svg without their background; as a template image it takes the color of the menu bar.
static NSImage *menuBarImage(void) {
	NSImage *img = [NSImage imageWithSize:NSMakeSize(18, 18)
	                              flipped:YES
	                       drawingHandler:^BOOL(NSRect r) {
		                       static const double left[][2] = {{13, 20}, {26, 23}, {26, 39}, {32, 44}, {19, 52}, {13, 47}};
		                       const double k = 18.0 / 44; // the shapes with their lines are 43 units wide, centered at (32, 36)
		                       [NSColor.blackColor set];
		                       for (int side = 0; side < 2; side++) {
			                       NSBezierPath *b = [NSBezierPath bezierPath];
			                       for (int i = 0; i < 6; i++) {
				                       double x = side ? 64 - left[i][0] : left[i][0];
				                       NSPoint p = NSMakePoint(9 + (x - 32) * k, 9 + (left[i][1] - 36) * k);
				                       i ? [b lineToPoint:p] : [b moveToPoint:p];
			                       }
			                       [b closePath];
			                       b.lineWidth = 4.5 * k;
			                       b.lineJoinStyle = NSLineJoinStyleRound;
			                       [b stroke];
		                       }
		                       return YES;
	                       }];
	img.template = YES;
	return img;
}

void wg_ui_open(const void *ico, int icoLen, const char *name) {
	appIcon = [[NSImage alloc] initWithData:[NSData dataWithBytes:ico length:icoLen]];
	NSString *n = str(name);
	wgOnMain(^{
		ctl = [WGController new];
		ctl.panel = newPanel();
		ctl.notice = newPanel();
		viewOf(ctl.notice).closesOnClick = true;
		item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
		item.button.image = menuBarImage();
		item.button.accessibilityLabel = n;
		[item.button addTrackingArea:[[NSTrackingArea alloc] initWithRect:NSZeroRect
		                                                          options:NSTrackingMouseEnteredAndExited | NSTrackingActiveAlways | NSTrackingInVisibleRect
		                                                            owner:ctl
		                                                         userInfo:nil]];
		item.menu = [NSMenu new];
		item.menu.autoenablesItems = NO;
		item.menu.delegate = ctl;
	});
}

void wg_ui_close(void) {
	wgOnMain(^{
		if (!item) {
			return;
		}
		[ctl.hoverTimer invalidate];
		[ctl.noticeTimer invalidate];
		[ctl hide];
		[ctl.notice orderOut:nil];
		wgEndNestedLoop();
		[[NSStatusBar systemStatusBar] removeStatusItem:item];
		item = nil;
	});
}

bool wgInNestedLoop(void) {
	return menuOpen || NSApp.modalWindow;
}

void wgEndNestedLoop(void) {
	if (menuOpen) {
		[item.menu cancelTracking];
	}
	if (NSApp.modalWindow) {
		[NSApp stopModalWithCode:NSModalResponseAbort];
	}
}

int wg_text_width(double size, int weight, const char *s) {
	return ceil([str(s) sizeWithAttributes:@{NSFontAttributeName : fontOf(size, weight)}].width);
}

bool wg_dark(void) {
	__block bool dark = false;
	wgOnMain(^{
		NSAppearanceName n = [NSApp.effectiveAppearance bestMatchFromAppearancesWithNames:@[ NSAppearanceNameAqua, NSAppearanceNameDarkAqua ]];
		dark = [n isEqual:NSAppearanceNameDarkAqua];
	});
	return dark;
}

void wg_panel_open(bool pinned) {
	wgOnMain(^{
		[ctl open:pinned];
	});
}

void wg_panel_hide(void) {
	wgOnMain(^{
		[ctl hide];
	});
}

void wg_panel_content(const wg_op *ops, int n, int w, int h) {
	NSRect icon = iconRect(), area = (item.button.window.screen ?: NSScreen.screens.firstObject).visibleFrame;
	double x = MAX(NSMinX(area) + 8, MIN(NSMidX(icon) - w / 2, NSMaxX(area) - w - 8));
	setContent(ctl.panel, ops, n, NSMakeRect(round(x), NSMinY(icon) - 6 - h, w, h));
}

void wg_notice_show(const wg_op *ops, int n, int w, int h) {
	wgOnMain(^{
		NSRect area = (item.button.window.screen ?: NSScreen.screens.firstObject).visibleFrame;
		setContent(ctl.notice, ops, n, NSMakeRect(NSMaxX(area) - w - 12, NSMaxY(area) - h - 12, w, h));
		[ctl.notice orderFrontRegardless];
		[ctl.noticeTimer invalidate];
		ctl.noticeTimer = timer(noticeTime, false, ^(NSTimer *t) {
			[ctl.notice orderOut:nil];
		});
	});
}

void wg_menu_add(int depth, int id, const char *label, bool checked, bool enabled) {
	NSMenu *m = item.menu;
	for (int i = 0; i < depth; i++) {
		NSMenuItem *parent = m.itemArray.lastObject;
		if (!parent.submenu) {
			parent.submenu = [NSMenu new];
			parent.submenu.autoenablesItems = NO;
		}
		m = parent.submenu;
	}
	if (!*label) {
		[m addItem:[NSMenuItem separatorItem]];
		return;
	}
	NSMenuItem *i = [[NSMenuItem alloc] initWithTitle:str(label) action:id ? @selector(choose:) : NULL keyEquivalent:@""];
	i.target = ctl;
	i.tag = id;
	i.state = checked ? NSControlStateValueOn : NSControlStateValueOff;
	i.enabled = enabled;
	[m addItem:i];
}

// onLoop runs a block on the main thread directly from the run loop. Menus and dialogs run an event loop of their own; started from a block
// of the main queue they would hold up that queue, and with it every wgOnMain, until they close.
static void onLoop(void (^block)(void)) {
	CFRunLoopPerformBlock(CFRunLoopGetMain(), kCFRunLoopCommonModes, block);
	CFRunLoopWakeUp(CFRunLoopGetMain());
}

void wg_menu_open(void) {
	onLoop(^{
		[item.button performClick:nil];
	});
}

void wg_menu_end(void) {
	wgOnMain(^{
		[item.menu cancelTracking];
	});
}

static bool confirm(NSString *title, NSString *text, NSString *details, NSString *ok, NSString *cancel) {
	[ctl hide];
	NSAlert *a = [NSAlert new];
	a.messageText = title;
	a.informativeText = text;
	a.icon = appIcon;
	[a addButtonWithTitle:ok].keyEquivalent = @""; // no default button, so that an accidental Return does nothing
	[a addButtonWithTitle:cancel].keyEquivalent = @"\e";
	if (details.length) {
		const double width = 280, maxHeight = 160;
		NSTextField *t = [NSTextField wrappingLabelWithString:details];
		t.font = [NSFont systemFontOfSize:NSFont.smallSystemFontSize];
		t.textColor = NSColor.secondaryLabelColor;
		double height = ceil([t sizeThatFits:NSMakeSize(width, CGFLOAT_MAX)].height);
		t.frame = NSMakeRect(0, 0, width, height);
		a.accessoryView = t;
		if (height > maxHeight) {
			NSScrollView *s = [[NSScrollView alloc] initWithFrame:NSMakeRect(0, 0, width + 16, maxHeight)];
			s.drawsBackground = NO;
			s.hasVerticalScroller = YES;
			s.documentView = t;
			a.accessoryView = s;
		}
	}
	NSRunningApplication *front = [NSWorkspace sharedWorkspace].frontmostApplication;
	[NSApp activateIgnoringOtherApps:YES];
	bool yes = [a runModal] == NSAlertFirstButtonReturn;
	if (NSApp.active && !NSApp.modalWindow && front.processIdentifier != getpid()) {
		[front activateWithOptions:0]; // macOS would leave this app active, without a window
	}
	return yes;
}

bool wg_confirm(const char *title, const char *text, const char *details, const char *ok, const char *cancel) {
	NSString *s[] = {str(title), str(text), str(details), str(ok), str(cancel)};
	NSString *t0 = s[0], *t1 = s[1], *t2 = s[2], *t3 = s[3], *t4 = s[4];
	__block bool yes = false;
	dispatch_semaphore_t done = dispatch_semaphore_create(0);
	onLoop(^{
		if (item) {
			yes = confirm(t0, t1, t2, t3, t4);
		}
		dispatch_semaphore_signal(done);
	});
	dispatch_semaphore_wait(done, DISPATCH_TIME_FOREVER);
	return yes;
}
