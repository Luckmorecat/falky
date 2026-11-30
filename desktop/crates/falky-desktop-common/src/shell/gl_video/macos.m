#import <AppKit/AppKit.h>

@interface FalkyShareView : NSView
@end
@implementation FalkyShareView
- (NSView *)hitTest:(NSPoint)point { return nil; }
@end

void *falky_appkit_canvas(NSView *parent) {
    NSView *view = [[FalkyShareView alloc] initWithFrame:NSMakeRect(0, 0, 1, 1)];
    view.hidden = YES;
    [parent addSubview:view];
    return view;
}

void falky_canvas_place(NSView *view, int x, int y, int width, int height, int scale) {
    NSView *parent = view.superview;
    CGFloat bottom = parent.isFlipped ? y : NSHeight(parent.bounds) - y - height;
    view.frame = NSMakeRect(x, bottom, width, height);
    view.hidden = NO;
}

void falky_canvas_drop(NSView *view) {
    [view removeFromSuperview];
    [view release];
}
