"""检查项目 Lucide 风格 SVG 的静态源稿约定，支持传入多个文件。"""

import argparse
import re
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

SVG = "{http://www.w3.org/2000/svg}"
ROOT = {
    "viewBox": "0 0 24 24",
    "fill": "none",
    "stroke": "currentColor",
    "stroke-width": "2",
    "stroke-linecap": "round",
    "stroke-linejoin": "round",
}
GEOMETRY = {
    "path": {"d"},
    "circle": {"cx", "cy", "r"},
    "ellipse": {"cx", "cy", "rx", "ry"},
    "rect": {"x", "y", "width", "height", "rx", "ry"},
    "line": {"x1", "y1", "x2", "y2"},
    "polygon": {"points"},
    "polyline": {"points"},
}


def check(path):
    if not re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*\.svg", path.name):
        raise ValueError("文件名须使用小写短横线")
    root = ET.parse(path).getroot()
    if root.tag != SVG + "svg" or any(root.get(k) != v for k, v in ROOT.items()):
        raise ValueError("请检查 SVG 命名空间、24 单位画布及标准描边属性")
    if set(root.attrib) - ROOT.keys() - {"width", "height"}:
        raise ValueError("根元素含额外样式或不支持的属性")
    shapes = 0
    for element in root.iter():
        if element is root:
            continue
        name = element.tag.removeprefix(SVG)
        if element.tag == SVG + "g" and not element.attrib:
            continue
        if element.tag != SVG + name or name not in GEOMETRY:
            raise ValueError(f"不支持的元素 {element.tag}")
        if not element.attrib or set(element.attrib) - GEOMETRY[name]:
            raise ValueError(f"{name} 仅允许几何属性，描边统一继承根元素")
        shapes += 1
    if not shapes:
        raise ValueError("缺少图形")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("files", nargs="+", type=Path)
    failed = False
    for file in parser.parse_args().files:
        try:
            check(file)
        except (ValueError, ET.ParseError, OSError) as error:
            print(f"{file}: {error}", file=sys.stderr)
            failed = True
    sys.exit(int(failed))
