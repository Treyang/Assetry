// 读取同目录下的结构化调研数据
#let data = json("data.json")
#let meta = data.meta
#let col-cap = meta.at("col_capability", default: "支持智能体")

// 配色定义（学术蓝链接、标准开源绿、源码可用琥珀黄、停滞暗红）
#let c-link   = rgb("#2471a3")
#let c-green  = rgb("#2e7d47")
#let c-amber  = rgb("#b96d12")
#let c-stall  = rgb("#8a4b4b")
#let c-muted  = luma(110)
#let c-banner = rgb("#f3f4f6")

#set page(
  paper: "a4",
  margin: (top: 15mm, bottom: 18mm, left: 12mm, right: 12mm),
  footer: context {
    set text(size: 7.8pt, fill: c-muted)
    stack(
      dir: ttb,
      spacing: 4.5pt,
      line(length: 100%, stroke: 0.4pt + luma(215)),
      grid(
        columns: (1fr, auto),
        [#meta.footer_left #h(0.4em)·#h(0.4em) #meta.as_of],
        [#counter(page).display()],
      ),
    )
  },
)

#set text(
  font: (
    "New Computer Modern",
    "Libertinus Serif",
    "Noto Serif CJK SC",
    "Songti SC",
    "STSong",
    "SimSun",
  ),
  size: 8.2pt,
  fill: luma(35),
  lang: "zh",
)

#align(center)[
  #text(size: 16pt, weight: "bold", fill: luma(20))[#meta.title_line1] \
  #v(3pt)
  #text(size: 15.5pt, weight: "bold", fill: luma(20))[#meta.title_line2]
]

#v(5pt)

#block(inset: (x: 4pt))[
  #set text(size: 8.6pt, fill: luma(95))
  #set par(leading: 0.72em, justify: true)
  数据截至 #meta.as_of。收录符合分类标准的全部开源项目，不设 Star 门槛。Stars 为当日实时计数（≈ 表示近似值）；「首发」为首次提交所在月份；项目状态依据最后提交时间划分：活跃 ≤ 30 天、放缓 30–120 天、停滞 > 120 天。#text(fill: c-amber)[琥珀色协议]代表源码可用协议（如 FSL / BSL）或协议缺失。Star 数低于 #meta.auto_derive_star_threshold 的项目，其「平台 / 形态」与「#col-cap」两列由项目简介及 README 自动推导生成。
]

#v(4pt)

#let active-sections = data.sections.filter(s => s.items.len() > 0)

#let build-rows(sections) = {
  let rows = ()
  let sec-total = sections.len()

  for (si, sec) in sections.enumerate() {
    let banner-title = if sec.show_count {
      [#sec.title（#sec.items.len()）]
    } else {
      [#sec.title]
    }

    rows.push(
      table.cell(
        colspan: 10,
        fill: c-banner,
        inset: (x: 4pt, y: 4.5pt),
        align: left,
      )[
        #text(weight: "bold", size: 8.5pt, fill: luma(25))[#banner-title]
        #if si == 0 [#metadata("start") <tbl-start>]
      ]
    )

    let item-total = sec.items.len()
    for (ii, item) in sec.items.enumerate() {
      let is-last = (si == sec-total - 1) and (ii == item-total - 1)
      let lic-color = if item.license_tone == "amber" { c-amber } else { c-green }
      let st-color = if item.status_tone == "active" {
        c-green
      } else if item.status_tone == "slowing" {
        c-amber
      } else {
        c-stall
      }

      rows.push(link(item.url)[#text(fill: c-link)[#item.name]])
      rows.push([#item.type])
      rows.push(box[#item.stars_display])
      rows.push(box[#text(fill: lic-color)[#item.license]])
      rows.push(box[#item.debut])
      rows.push([#item.platform])
      rows.push([#item.agents])
      rows.push(box[#item.last_update])
      rows.push(box[#str(item.commits)])
      rows.push(box[
        #text(fill: st-color, weight: "bold")[#item.status_label]
        #if is-last [#metadata("end") <tbl-end>]
      ])
    }
  }
  rows
}

#table(
  columns: (1.55fr, 1.05fr, auto, auto, auto, 1.55fr, 1.65fr, auto, auto, auto),
  align: (left, left, right, left, left, left, left, right, right, left),
  stroke: none,
  inset: (x: 3.5pt, y: 3.4pt),

  table.header(
    repeat: true,
    table.cell(colspan: 10, align: left, inset: (x: 0pt, top: 0pt, bottom: 3pt))[
      #context {
        let starts = query(<tbl-start>)
        if starts.len() > 0 and here().page() > starts.first().location().page() {
          text(size: 8pt, fill: c-muted)[（续上页）]
        }
      }
    ],
    table.hline(stroke: 0.85pt + luma(30)),
    [*项目*], [*类型*], [*Stars*], [*协议*], [*首发*],
    [*平台 / 形态*], [*#col-cap*], [*最近更新*], [*提交数*], [*状态*],
    table.hline(stroke: 0.5pt + luma(60)),
  ),

  ..build-rows(active-sections),

  table.footer(
    repeat: true,
    table.hline(stroke: 0.45pt + luma(200)),
    table.cell(colspan: 10, align: right, inset: (x: 0pt, top: 3pt, bottom: 0pt))[
      #context {
        let ends = query(<tbl-end>)
        if ends.len() > 0 and here().page() < ends.first().location().page() {
          text(size: 8pt, fill: c-muted)[（接下页）]
        }
      }
    ],
  ),
)
