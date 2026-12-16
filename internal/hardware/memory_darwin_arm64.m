#import <Metal/Metal.h>

unsigned long long micaMetalBudget(void) {
    @autoreleasepool {
        id<MTLDevice> device = MTLCreateSystemDefaultDevice();
        NSUInteger bytes = device.recommendedMaxWorkingSetSize;
#if !__has_feature(objc_arc)
        [device release];
#endif
        return bytes;
    }
}
