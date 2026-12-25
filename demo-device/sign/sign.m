// sign
//
// Stands in the place of every program of the simulated iPhone that a person could open beside the visitor's app
// (closed.go): Safari, Settings, Messages, all of them are this one. It says why nothing else is here, and makes a file, so
// that the program outside knows of it and brings the app back. It opens nothing and asks nobody.
//
// Objective-C, because the compiler needs a second for UIKit then. Swift has to read all of it first.
#import <UIKit/UIKit.h>

@interface Sign : UIResponder <UIApplicationDelegate, UIWindowSceneDelegate>
@property(nonatomic, strong) UIWindow *window;
@end

@implementation Sign

- (void)scene:(UIScene *)scene willConnectToSession:(UISceneSession *)session options:(UISceneConnectionOptions *)options {
  if (![scene isKindOfClass:[UIWindowScene class]]) return;
  UIViewController *page = [[UIViewController alloc] init];
  page.view.backgroundColor = [UIColor colorWithRed:31 / 255.0 green:41 / 255.0 blue:55 / 255.0 alpha:1];
  UILabel *words = [[UILabel alloc] initWithFrame:CGRectInset(page.view.bounds, 36, 0)];
  words.autoresizingMask = UIViewAutoresizingFlexibleWidth | UIViewAutoresizingFlexibleHeight;
  words.numberOfLines = 0;
  words.textAlignment = NSTextAlignmentCenter;
  words.textColor = [UIColor whiteColor];
  words.font = [UIFont systemFontOfSize:22 weight:UIFontWeightSemibold];
  words.text = @"This leads out of the app.\n\nIn a demo you can use only the app itself. You will be back in it in a moment.";
  [page.view addSubview:words];
  self.window = [[UIWindow alloc] initWithWindowScene:(UIWindowScene *)scene];
  self.window.rootViewController = page;
  [self.window makeKeyAndVisible];
}

- (void)sceneDidBecomeActive:(UIScene *)scene {
  NSString *file = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"DemoSignFile"];
  if (file != nil) [[NSFileManager defaultManager] createFileAtPath:file contents:nil attributes:nil];
}

@end

int main(int argc, char *argv[]) {
  @autoreleasepool {
    return UIApplicationMain(argc, argv, nil, NSStringFromClass([Sign class]));
  }
}
