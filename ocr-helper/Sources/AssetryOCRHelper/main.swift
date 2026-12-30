import AssetryOCRCore
import Foundation
import AppKit
import ImageIO
import AVFoundation

@main
struct AssetryOCRHelperCLI {
    static func main() async {
        let args = Array(CommandLine.arguments.dropFirst())
        if args.count == 2 && args[0] == "--photo-preview" || args.count == 3 && args[0] == "--photo-pair" {
            guard let data = await photo(args) else { Foundation.exit(1) }
            FileHandle.standardOutput.write(data)
            return
        }
        if args.count == 3 && args[0] == "--doc-preview" {
            let res = ThumbnailGenerator.generateJPEG(sourceURL: URL(fileURLWithPath: args[1]), outURL: URL(fileURLWithPath: args[2]), pixelSize: 640, scale: 2.0, timeout: 12)
            Foundation.exit(res.status == "ready" ? 0 : 1)
        }
        Foundation.exit(OCRHelperCLI.run(arguments: args))
    }

    // 单次按需读取，输出限定为拍摄参数、合成预览或配对结果。定位信息不离开进程。
    private static func photo(_ args: [String]) async -> Data? {
        let url = URL(fileURLWithPath: args[1])
        guard let src = CGImageSourceCreateWithURL(url as CFURL, nil),
              let fields = CGImageSourceCopyPropertiesAtIndex(src,0,nil) as? [String:Any] else { return nil }
        if args[0] == "--photo-pair" {
            let maker = fields[kCGImagePropertyMakerAppleDictionary as String] as? [String:Any]
            let key = maker?["17"] as? String
            let asset = AVURLAsset(url: URL(fileURLWithPath: args[2]), options: [AVURLAssetAllowsCellularAccessKey:false])
            var matched = false
            if let key, !key.isEmpty, let fields = try? await asset.load(.metadata) {
                for field in fields where field.identifier == .quickTimeMetadataContentIdentifier {
                    if let value = try? await field.load(.stringValue), value == key { matched = true; break }
                }
            }
            return try? JSONSerialization.data(withJSONObject:["paired":matched])
        }
        let options: [CFString:Any] = [kCGImageSourceCreateThumbnailFromImageAlways:true,
            kCGImageSourceCreateThumbnailWithTransform:true, kCGImageSourceThumbnailMaxPixelSize:2048]
        guard let image = CGImageSourceCreateThumbnailAtIndex(src,0,options as CFDictionary),
              let jpg = NSBitmapImageRep(cgImage:image).representation(using:.jpeg,properties:[.compressionFactor:0.9]) else { return nil }
        let exif = fields[kCGImagePropertyExifDictionary as String] as? [String:Any]
        let tiff = fields[kCGImagePropertyTIFFDictionary as String] as? [String:Any]
        var info: [String] = []
        if let camera = tiff?["Model"] as? String { info.append(camera) }
        if let focal = exif?["FocalLength"] as? NSNumber { info.append("\(focal) mm") }
        if let aperture = exif?["FNumber"] as? NSNumber { info.append("ƒ/\(aperture)") }
        if let time = exif?["ExposureTime"] as? NSNumber { info.append("\(time) s") }
        if let iso = (exif?["ISOSpeedRatings"] as? [NSNumber])?.first { info.append("ISO \(iso)") }
        return try? JSONSerialization.data(withJSONObject:["image":jpg.base64EncodedString(),"info":info])
    }
}
